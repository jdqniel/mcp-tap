"use strict";

// Everything shown here comes from an untrusted server, so text only ever
// enters the page through textContent.

const $ = (id) => document.getElementById(id);
const count = (n) => n.toLocaleString("en-US");
const plural = (n, noun) => `${count(n)} ${noun}${n === 1 ? "" : "s"}`;
const millis = (ms) =>
  ms < 10 ? `${ms.toFixed(1)} ms` : ms < 1000 ? `${ms.toFixed(0)} ms` : `${(ms / 1000).toFixed(2)} s`;
const bytes = (n) =>
  n < 1024 ? `${n} B` : n < 1048576 ? `${(n / 1024).toFixed(1)} KB` : `${(n / 1048576).toFixed(1)} MB`;
const clock = (t) => new Date(t).toLocaleTimeString([], { hour12: false });

function el(tag, className, ...children) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  node.append(...children);
  return node;
}
const cell = (text, className) => el("td", className, text);
const callName = (e) =>
  el("td", "", el("code", "", e.tool || e.method), e.direction === "server_to_client" ? " from server" : "");

function fill(id, rows) {
  $(id).tBodies[0].replaceChildren(...rows);
  $(id).hidden = rows.length === 0;
}

const SVG = "http://www.w3.org/2000/svg";
// Two segments scaled to the heaviest tool. SVG attributes carry the widths
// because the page's security policy rules out inline styles.
function bar(tool, heaviest) {
  const svg = document.createElementNS(SVG, "svg");
  svg.setAttribute("class", "bar");
  svg.setAttribute("role", "img");
  const label = `${tool.name}: ${count(tool.description_tokens)} description tokens, ${count(tool.schema_tokens)} schema tokens`;
  svg.setAttribute("aria-label", label);
  const title = document.createElementNS(SVG, "title");
  title.textContent = label;
  svg.append(title);
  let x = 0;
  for (const part of ["description", "schema"]) {
    const width = (100 * tool[`${part}_tokens`]) / heaviest;
    const rect = document.createElementNS(SVG, "rect");
    rect.setAttribute("class", part);
    rect.setAttribute("x", `${x}%`);
    rect.setAttribute("width", `${Math.max(width - 0.4, 0)}%`);
    rect.setAttribute("height", "12");
    rect.setAttribute("rx", "2");
    svg.append(rect);
    x += width;
  }
  return svg;
}

function drawTools(s) {
  if (!s.tools_listed) return;
  $("context-title").textContent =
    `${plural(s.tools.length, "tool")} cost about ${count(s.tool_tokens)} tokens of context`;
  const unused = s.tools.filter((t) => t.calls === 0);
  const wasted = unused.reduce((sum, t) => sum + t.total_tokens, 0);
  $("context-note").textContent = unused.length
    ? `Not called yet: ${plural(unused.length, "tool")}, about ${count(wasted)} tokens.`
    : "Every tool has been called at least once.";
  $("legend").hidden = s.tools.length === 0;
  const heaviest = Math.max(1, ...s.tools.map((t) => t.description_tokens + t.schema_tokens));
  fill("tools", s.tools.map((t) =>
    el("tr", "",
      el("td", "", el("code", "", t.name)),
      el("td", "wide", bar(t, heaviest)),
      cell(count(t.total_tokens), "n"),
      cell(count(t.description_tokens), "n quiet"),
      cell(count(t.schema_tokens), "n quiet"),
      cell(count(t.calls), "n"))));
}

const RESULT = { ok: "OK", cancelled: "Cancelled", unanswered: "No response" };
function result(e) {
  if (e.status in RESULT) return cell(RESULT[e.status], e.status === "ok" ? "" : "quiet");
  const kind = e.status === "rpc_error" ? `Error ${e.error_code || ""}`.trim() : "Tool error";
  return cell(e.error_message ? `${kind}: ${e.error_message}` : kind, "message bad");
}

let waiting = []; // cells of in-flight calls, with their start in local time

function drawCalls({ summary: s, recent, now }) {
  const skew = Date.now() - new Date(now);
  waiting = [];
  const inFlight = s.in_flight.map((e) => {
    const elapsed = cell("", "n");
    waiting.push({ elapsed, start: new Date(e.time).getTime() + skew });
    return el("tr", "", cell(clock(e.time), "quiet"), callName(e), cell("Waiting", "quiet"), elapsed, cell("", "n"));
  });
  tick();
  const done = recent.map((e) =>
    el("tr", "",
      cell(clock(e.time), "quiet"),
      callName(e),
      result(e),
      cell(millis(e.latency_ms || 0), "n"),
      cell(e.response_bytes ? bytes(e.response_bytes) : "", "n quiet")));
  fill("calls", inFlight.reverse().concat(done));

  if (s.calls + s.in_flight.length === 0) return;
  $("calls-title").textContent = `${plural(s.calls, "call")}, ${plural(s.errors, "error")}`;
  const notes = [];
  if (s.latency.max_ms) notes.push(`Half finish within ${millis(s.latency.p50_ms)}, 95% within ${millis(s.latency.p95_ms)}.`);
  if (s.errors) notes.push(`${(100 * s.error_rate).toFixed(1)}% of answered calls failed.`);
  const problems = Object.entries(s.anomalies).map(([reason, n]) => `${n} × ${reason}`);
  if (problems.length) notes.push(`Protocol problems: ${problems.join(", ")}.`);
  if (s.calls > recent.length) notes.push(`Showing the last ${recent.length}.`);
  $("calls-note").textContent = notes.join(" ");
}

function drawLatency(s) {
  $("latency-section").hidden = s.groups.length === 0;
  fill("latency", s.groups.map((g) =>
    el("tr", "",
      callName(g),
      cell(count(g.calls), "n"),
      cell(count(g.errors), g.errors ? "n bad" : "n quiet"),
      cell(millis(g.latency.p50_ms), "n"),
      cell(millis(g.latency.p95_ms), "n"),
      cell(millis(g.latency.max_ms), "n quiet"))));
}

function tick() {
  for (const { elapsed, start } of waiting) elapsed.textContent = millis(Math.max(0, Date.now() - start));
}
setInterval(tick, 100);

let exited = false;
const stream = new EventSource("api/events");
stream.onmessage = ({ data }) => {
  const state = JSON.parse(data);
  const s = state.summary;
  const name = s.server_name ? `${s.server_name} ${s.server_version}`.trim() : s.command;
  if (name) {
    $("server").textContent = name;
    document.title = `mcp-tap: ${name}`;
  }
  exited = s.exit_code !== null;
  $("status").textContent = exited ? `Server exited with code ${s.exit_code}` : "Live";
  drawTools(s);
  drawCalls(state);
  drawLatency(s);
};
stream.onerror = () => {
  waiting = [];
  if (!exited) $("status").textContent = "Disconnected. Showing the last state received.";
};
