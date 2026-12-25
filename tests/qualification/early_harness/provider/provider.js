// Stand-in for both model providers, for test-launcher.sh (#445). It runs in a container whose only network is
// loopback, which the attempt under test shares, so nothing the harness sends can leave the machine. It
// listens on 127.0.0.1: HTTPS on 9443 for Codex, HTTP on 9000 for Claude Code, and DNS on UDP 53, which
// answers that no name exists. The harness's first model call for its prompt is answered with one call of its
// shell tool, COMMAND; the call that carries that tool's output, with a final message. Almost every other path
// gets a 404, so a passing run shows nothing about a real provider's answers.
// It prints one JSON line per event: {"dns": name}, {"request": "METHOD path"}, and for a model call also
// harness, model, effort, whether its credential is the made-up one, and did: "call", "end" or "none".
// Usage: node provider.js KEY CERT CREDENTIAL COMMAND
"use strict";
const fs = require("fs"), zlib = require("zlib");
const [key, cert, credential, command] = process.argv.slice(2);
const say = (o) => fs.writeSync(1, JSON.stringify(o) + "\n");

const events = (res, list) => {
  res.writeHead(200, { "content-type": "text/event-stream" });
  res.end(list.map(([type, d]) => `event: ${type}\ndata: ${JSON.stringify({ type, ...d })}\n\n`).join(""));
};
const json = (res, code, o) => { res.writeHead(code, { "content-type": "application/json" }); res.end(JSON.stringify(o)); };

// OpenAI's Responses API, as Codex calls it: its shell is exec_command, called from JavaScript given to the tool exec.
// Codex also asks for a title for its thread, with the same prompt and tools: that call gets no tool call.
function codex(q, res, req) {
  const mine = JSON.parse(req.headers["x-codex-turn-metadata"] || "{}").thread_source === "user";
  const offered = q.input.some((i) => i.type === "additional_tools" && i.tools.some((g) => g.tools?.some((t) => t.type === "custom" && t.name === "exec")));
  const did = q.input.some((i) => i.type === "custom_tool_call_output" && i.call_id === "call-1") ? "end" : mine && offered ? "call" : "none";
  const item = did === "call"
    ? { type: "custom_tool_call", id: "ctc-1", call_id: "call-1", name: "exec", input: `text(await tools.exec_command(${JSON.stringify({ cmd: command })}))` }
    : { type: "message", id: "msg-1", role: "assistant", content: [{ type: "output_text", text: "done" }] };
  events(res, [["response.created", { response: { id: "resp-1" } }], ["response.output_item.done", { output_index: 0, item }],
    ["response.completed", { response: { id: "resp-1", usage: { input_tokens: 1, output_tokens: 1, total_tokens: 2 } } }]]);
  return { harness: "codex-cli", model: q.model, effort: q.reasoning?.effort, did };
}

// Anthropic's Messages API, as Claude Code calls it.
function claude(q, res) {
  const done = q.messages.some((m) => Array.isArray(m.content) && m.content.some((c) => c.type === "tool_result" && c.tool_use_id === "toolu_1"));
  const did = done ? "end" : (q.tools || []).some((t) => t.name === "Bash") ? "call" : "none";
  const call = did === "call";
  events(res, [
    ["message_start", { message: { id: "msg_1", type: "message", role: "assistant", model: q.model, content: [], stop_reason: null, stop_sequence: null, usage: { input_tokens: 1, output_tokens: 1 } } }],
    ["content_block_start", { index: 0, content_block: call ? { type: "tool_use", id: "toolu_1", name: "Bash", input: {} } : { type: "text", text: "" } }],
    ["content_block_delta", { index: 0, delta: call ? { type: "input_json_delta", partial_json: JSON.stringify({ command }) } : { type: "text_delta", text: "done" } }],
    ["content_block_stop", { index: 0 }],
    ["message_delta", { delta: { stop_reason: call ? "tool_use" : "end_turn", stop_sequence: null }, usage: { output_tokens: 1 } }], ["message_stop", {}]]);
  return { harness: "claude-code", model: q.model, effort: q.output_config?.effort, did };
}

function answer(req, res) {
  const chunks = [];
  req.on("data", (c) => chunks.push(c)).on("end", () => {
    const path = req.url.split("?")[0], request = `${req.method} ${path}`;
    const model = req.method !== "POST" ? null : path.endsWith("/responses") ? codex : path.endsWith("/v1/messages") ? claude : null;
    if (model) {
      let body = Buffer.concat(chunks);
      if (req.headers["content-encoding"] === "zstd") body = zlib.zstdDecompressSync(body);
      return say({ request, credential: req.headers.authorization === `Bearer ${credential}`, ...model(JSON.parse(body), res, req) });
    }
    say({ request });
    // Codex asks where its account's workspace is before it starts.
    if (path.includes("accounts/check")) return json(res, 200, { default_account_id: "stand-in",
      accounts: [{ id: "stand-in", workspace_backend_origin: "https://127.0.0.1:9443", account_routing_override: "NO_CONSTRAINT", plan_type: "pro" }] });
    // Codex tries a WebSocket first. This answer makes it use HTTPS at once; after a 404 it tries ten times.
    json(res, req.headers.upgrade ? 426 : 404, {});
  });
}

require("https").createServer({ key: fs.readFileSync(key), cert: fs.readFileSync(cert) }, answer).listen(9443, "127.0.0.1");
require("http").createServer(answer).listen(9000, "127.0.0.1");
const dns = require("dgram").createSocket("udp4");
dns.on("message", (m, from) => {
  const labels = [];
  let i = 12;
  for (; m[i]; i += m[i] + 1) labels.push(m.toString("latin1", i + 1, i + 1 + m[i]));
  say({ dns: labels.join(".").toLowerCase() });
  // The question back, with no answer: QR, RD and RA set, and the code NXDOMAIN.
  const reply = Buffer.concat([m.subarray(0, 2), Buffer.from([0x81, 0x83, 0, 1, 0, 0, 0, 0, 0, 0]), m.subarray(12, i + 5)]);
  dns.send(reply, from.port, from.address);
});
dns.bind(53, "127.0.0.1");
