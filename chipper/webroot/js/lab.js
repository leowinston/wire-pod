// The lab page. Everything shown here came from somewhere else (the robot, a
// rule, an add-on), so it only ever goes in as text, never as HTML.
"use strict";

const $ = (id) => document.getElementById(id);
const MAX_EVENTS = 40;
let actions = [];
let actionsKey = "";
let wasConnected = null;

const eventNames = new Set([
  "cube.tapped", "cube.moved", "cube.up_axis", "touched", "docked", "undocked",
  "heard", "clock.minute", "robot.connected", "robot.disconnected",
]);

function el(tag, text, className) {
  const node = document.createElement(tag);
  if (text !== undefined) node.textContent = text;
  if (className) node.className = className;
  return node;
}

function problem(text) {
  $("problem").textContent = text || "";
  $("problem").hidden = !text;
}

async function api(method, path, body) {
  const options = { method };
  if (body !== undefined) {
    options.headers = { "Content-Type": "application/json" };
    options.body = JSON.stringify(body);
  }
  const response = await fetch("/api/lab/" + path, options);
  if (response.status === 404 && method === "GET") {
    throw new Error("The lab is off. Start wire-pod with WIREPOD_MODE=simulator to use it.");
  }
  const answer = await response.json().catch(() => null);
  if (!response.ok) throw new Error((answer && answer.error) || "wire-pod said no (" + response.status + ")");
  return answer;
}

// runs what a button does, and says so on the page when it fails
function attempt(work) {
  return async (event) => {
    if (event) event.preventDefault();
    const button = event && (event.submitter || event.currentTarget);
    if (button) button.disabled = true;
    try {
      problem("");
      await work(event);
    } catch (err) {
      problem(err.message);
    } finally {
      if (button) button.disabled = false;
    }
  };
}

function json(text, what) {
  if (!text.trim()) return undefined;
  try {
    return JSON.parse(text);
  } catch {
    throw new Error("Check the JSON in this field: " + what);
  }
}

function showStatus(status) {
  const robot = status.robot;
  const who = status.mode === "simulator" ? "Simulated Vector" : "Vector";
  const line = $("connection");
  line.className = robot.connected ? "on" : "";
  line.textContent = robot.connected
    ? who + " is connected" + (robot.busy ? ", busy with " + robot.busy : "")
    : who + " isn't connected. Waiting for him.";
  $("stop").disabled = !robot.connected;
  $("panels").hidden = false;

  const list = $("state");
  list.replaceChildren();
  const known = Object.entries(robot.state).sort(([a], [b]) => a.localeCompare(b));
  if (!known.length) list.append(el("dt", "Nothing known yet"), el("dd", ""));
  for (const [key, value] of known) {
    list.append(el("dt", key.replace(/[._]/g, " ")), el("dd", value === true ? "yes" : value === false ? "no" : String(value)));
  }
  if (wasConnected !== robot.connected) {
    wasConnected = robot.connected;
    refreshActions().catch((err) => problem(err.message));
  }
}

function showEvent(event) {
  const item = el("li");
  item.append(el("span", new Date(event.time).toLocaleTimeString() + " ", "quiet"), el("span", event.name, "name"));
  const data = Object.entries(event.data).map(([k, v]) => k + ": " + (typeof v === "object" ? JSON.stringify(v) : v));
  if (data.length) item.append(el("div", data.join(", "), "quiet"));
  $("events").prepend(item);
  while ($("events").children.length > MAX_EVENTS) $("events").lastChild.remove();
  if (!eventNames.has(event.name) && !/^(action|rule)\./.test(event.name)) {
    eventNames.add(event.name);
    showEventNames();
  }
}

function showEventNames() {
  $("event-names").replaceChildren(...[...eventNames].sort().map((name) => {
    const option = el("option");
    option.value = name;
    return option;
  }));
}

// a starting point for the arguments, from the action's schema
function example(schema) {
  const out = {};
  const required = schema.required || [];
  for (const [name, p] of Object.entries(schema.properties || {})) {
    if (!required.includes(name)) continue;
    if (p.enum) out[name] = p.enum[0];
    else if (p.type === "boolean") out[name] = true;
    else if (p.type === "number" || p.type === "integer") out[name] = Math.min(Math.max(30, p.minimum ?? 0), p.maximum ?? 30);
    else if (p.type === "array") out[name] = Array(p.minItems || 1).fill(p.items && p.items.pattern ? "#00ff80" : "");
    else out[name] = name === "text" ? "Hello" : "";
  }
  return JSON.stringify(out);
}

async function refreshActions() {
  actions = await api("GET", "actions");
  const key = JSON.stringify(actions);
  if (key === actionsKey) return;
  actionsKey = key;
  $("actions").replaceChildren(...actions.map((action) => {
    const item = el("li");
    const details = el("details");
    const summary = el("summary", action.name, "name");
    details.append(summary, el("div", action.description, "quiet"));
    const form = el("form", undefined, "row");
    const args = el("input");
    args.value = example(action.parameters);
    args.setAttribute("aria-label", "Arguments for " + action.name);
    const go = el("button", "Try it");
    go.type = "submit";
    form.append(args, go);
    form.addEventListener("submit", attempt(() =>
      api("POST", "run", { action: action.name, args: json(args.value, "arguments") || {} })));
    details.append(form);
    item.append(details);
    return item;
  }));
  const select = document.querySelector("#new-rule [name=action]");
  const chosen = select.value;
  select.replaceChildren(...actions.map((action) => {
    const option = el("option", action.name);
    option.value = action.name;
    return option;
  }));
  if (actions.some((a) => a.name === chosen)) select.value = chosen;
  fillArgs();
}

function fillArgs() {
  const form = $("new-rule");
  const action = actions.find((a) => a.name === form.elements.action.value);
  form.elements.args.value = action ? example(action.parameters) : "";
}

async function refreshRules() {
  const rules = await api("GET", "rules");
  const list = $("rules");
  list.replaceChildren();
  if (!rules.length) list.append(el("li", "No rules yet.", "quiet"));
  for (const rule of rules) {
    const item = el("li");
    const label = el("label", undefined, "row");
    const on = el("input");
    on.type = "checkbox";
    on.checked = rule.enabled;
    on.style.width = "20px";
    on.addEventListener("change", attempt(async () => {
      try {
        await api("POST", "rules/" + encodeURIComponent(rule.id) + "/enabled", { enabled: on.checked });
      } finally {
        await refreshRules();
      }
    }));
    label.append(on, el("span", rule.name || rule.id, "name"));
    const only = [rule.match, rule.while].filter(Boolean).map((m) => JSON.stringify(m)).join(" while ");
    const remove = el("button", "Remove");
    remove.type = "button";
    remove.addEventListener("click", attempt(async () => {
      await api("DELETE", "rules/" + encodeURIComponent(rule.id));
      await refreshRules();
    }));
    item.append(label,
      el("div", rule.on + (only ? " " + only : "") + " → " + rule.do.map((s) => s.action).join(", "), "quiet"), remove);
    list.append(item);
  }
}

$("stop").addEventListener("click", attempt(() => api("POST", "stop", {})));
document.querySelector("#new-rule [name=action]").addEventListener("change", fillArgs);
$("new-rule").addEventListener("submit", attempt(async () => {
  const form = $("new-rule").elements;
  await api("POST", "rules", {
    name: form.name.value,
    enabled: true,
    on: form.on.value.trim(),
    match: json(form.match.value, "only if the event has"),
    while: json(form.while.value, "only while"),
    do: [{ action: form.action.value, args: json(form.args.value, "arguments") || {} }],
  });
  $("new-rule").reset();
  fillArgs();
  await refreshRules();
}));

let lastSeq = 0;
function listen() {
  const stream = new EventSource("/api/lab/stream");
  stream.onmessage = (message) => {
    const event = JSON.parse(message.data);
    if (event.seq <= lastSeq) return;
    lastSeq = event.seq;
    showEvent(event);
  };
  // also after wire-pod was restarted: its events count from 1 again
  stream.onopen = async () => {
    lastSeq = 0;
    $("events").replaceChildren();
    for (const event of await api("GET", "events")) {
      lastSeq = event.seq;
      showEvent(event);
    }
    refreshRules().catch((err) => problem(err.message));
  };
}

let away = false;
async function poll() {
  try {
    showStatus(await api("GET", "status"));
    if (away) problem("");
    away = false;
  } catch (err) {
    away = true;
    $("connection").className = "";
    $("connection").textContent = "";
    $("stop").disabled = true;
    problem(err instanceof TypeError ? "wire-pod isn't running. This page carries on when it is back." : err.message);
  }
  setTimeout(poll, 1000);
}

showEventNames();
poll();
listen();
