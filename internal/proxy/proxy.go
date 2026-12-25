// Package proxy runs a stdio MCP server as a child process and relays its
// stdin and stdout byte for byte.
package proxy

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"
)

// drainIdle is how long to wait for more output once the server has exited.
// It only matters when a grandchild inherited stdout and keeps it open.
const drainIdle = 2 * time.Second

// Observer sees a copy of the traffic. It is always called before the bytes
// are forwarded, so a request is observed before its response can exist.
// Implementations must not block.
type Observer interface {
	io.Writer
	Flush()
}

// Config describes one proxied session.
type Config struct {
	Command []string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer

	Requests  Observer // client to server
	Responses Observer // server to client
}

// Run starts the server and relays traffic until it exits, returning the exit
// code mcp-tap should mirror. err is non-nil only if the server never started.
func Run(ctx context.Context, cfg Config) (exitCode int, err error) {
	cmd := exec.Command(cfg.Command[0], cfg.Command[1:]...)
	cmd.Stderr = cfg.Stderr
	cmd.WaitDelay = drainIdle

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return 1, err
	}
	// An explicit pipe rather than cmd.StdoutPipe: Wait would close the latter
	// on exit and could discard output that has not been relayed yet.
	stdout, childStdout, err := os.Pipe()
	if err != nil {
		return 1, err
	}
	defer func() { _ = stdout.Close() }()
	cmd.Stdout = childStdout

	// Without a handler, writing to a client that has gone away would kill
	// this process before it could finish the trace.
	signals := make(chan os.Signal, 8)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGPIPE)
	defer signal.Stop(signals)

	err = cmd.Start()
	_ = childStdout.Close()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return 127, err
		}
		return 126, err
	}

	exited := make(chan struct{})
	go relaySignals(ctx, cmd.Process, signals, exited)

	// This goroutine may outlive Run: a read from the client's stdin cannot be
	// interrupted, and there is nobody left to deliver the data to.
	go func() {
		pump(stdin, cfg.Stdin, cfg.Requests)
		_ = stdin.Close()
		// If the server closed its stdin, let the client find out too.
		if c, ok := cfg.Stdin.(io.Closer); ok {
			_ = c.Close()
		}
	}()

	drained := make(chan struct{})
	out := &drainReader{File: stdout}
	go func() {
		defer close(drained)
		pump(cfg.Stdout, out, cfg.Responses)
		// If the client went away, let the server find out on its next write.
		_ = stdout.Close()
	}()

	_ = cmd.Wait() // the outcome is read from ProcessState
	close(exited)
	out.finish()
	<-drained
	return exitStatus(cmd.ProcessState), nil
}

// pump copies src to dst through obs until either side ends.
func pump(dst io.Writer, src io.Reader, obs Observer) {
	defer obs.Flush()
	buf := make([]byte, 64<<10)
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			_, _ = obs.Write(buf[:n])
			if _, err := dst.Write(buf[:n]); err != nil {
				return
			}
		}
		if readErr != nil {
			return
		}
	}
}

func relaySignals(ctx context.Context, p *os.Process, signals <-chan os.Signal, exited <-chan struct{}) {
	done := ctx.Done()
	for {
		select {
		case s := <-signals:
			if s == syscall.SIGPIPE {
				continue
			}
			// Windows can only kill.
			if err := p.Signal(s); err != nil && !errors.Is(err, os.ErrProcessDone) {
				_ = p.Kill()
			}
		case <-done:
			_ = p.Kill()
			done = nil
		case <-exited:
			return
		}
	}
}

func exitStatus(ps *os.ProcessState) int {
	if ps == nil {
		return 1
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ps.ExitCode()
}

// drainReader reads the server's stdout. After finish it keeps returning data
// that is already in flight but gives up once the pipe has been idle for
// drainIdle. On platforms without pipe deadlines it waits for EOF instead.
type drainReader struct {
	*os.File
	finishing atomic.Bool
}

func (r *drainReader) finish() {
	r.finishing.Store(true)
	_ = r.SetReadDeadline(time.Now().Add(drainIdle))
}

func (r *drainReader) Read(p []byte) (int, error) {
	if r.finishing.Load() {
		_ = r.SetReadDeadline(time.Now().Add(drainIdle))
	}
	return r.File.Read(p)
}
