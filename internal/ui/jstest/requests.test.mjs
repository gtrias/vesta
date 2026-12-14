import { test } from "node:test";
import assert from "node:assert/strict";
import { setAliases } from "../assets/colors.js";
import { REQUEST_CAP, capRequests, clientLabel, providerName, requestRow } from "../assets/requests.js";

const AT = "2026-12-01T10:00:00Z";

const OK = {
  id: 7,
  at: AT,
  host: "dev",
  deployment: "inkling",
  recipe: "inkling-2-mini.basalt.256k",
  client: "harness-a",
  api: "chat",
  status: 200,
  outcome: "ok",
  prompt_tokens: 1200,
  cached_tokens: 1000,
  output_tokens: 300,
  ttft_ms: 500,
  duration_ms: 9000,
  decode_tps: 42.25,
  prefill_tps: 2400,
  draft_offered: 0,
  draft_accepted: 0,
  effort: "",
};

test("capRequests sorts newest first, keeps the first record per id and caps the list", () => {
  const list = [
    { ...OK, id: 1 },
    { ...OK, id: 3 },
    { ...OK, id: 3, client: "dup" },
    { ...OK, id: 2 },
  ];
  const kept = capRequests(list);
  assert.deepEqual(
    kept.map((r) => r.id),
    [3, 2, 1],
  );
  assert.equal(kept[0].client, "harness-a");
  const many = Array.from({ length: REQUEST_CAP + 5 }, (_, i) => ({ ...OK, id: i + 1 }));
  const capped = capRequests(many);
  assert.equal(capped.length, REQUEST_CAP);
  assert.equal(capped[0].id, REQUEST_CAP + 5);
});

test("requestRow formats an OK request into eight cells and the id cell", () => {
  const html = requestRow(OK);
  assert.match(html, /^<tr data-id="7">/);
  assert.equal((html.match(/<td/g) || []).length, 9);
  assert.match(html, /<td class="c-client" title="harness-a">harness-a<\/td>/);
  assert.match(html, /<td class="c-model"><i class="sw round"[^>]*><\/i>inkling<\/td>/);
  assert.match(html, /<td class="c-pool"><\/td>/);
  assert.match(html, /<td class="c-tokens r">1,200 \/ 1,000 \/ 300<\/td>/);
  assert.match(html, /<td class="c-tps r">42\.3<\/td>/);
  assert.match(html, /<td class="c-ttft r">0\.50 s<\/td>/);
  assert.match(html, /<td class="c-outcome"><span class="outcome">OK<\/span><\/td>/);
});

test("requestRow shows the request id in the row's title and the id cell, escaped", () => {
  const html = requestRow({ ...OK, request_id: "req_0123456789ab" });
  assert.match(html, /^<tr data-id="7" title="Request ID req_0123456789ab">/);
  assert.match(html, /<td class="c-rid">req_0123456789ab<\/td><\/tr>$/);
  assert.match(requestRow({ ...OK, request_id: '"><b>' }), /title="Request ID &quot;&gt;&lt;b&gt;"/);
  assert.match(requestRow(OK), /<td class="c-rid"><\/td><\/tr>$/); // a row made before ids has none
});

test("requestRow shows the alias of a known deployment", () => {
  const html = requestRow({ ...OK, deployment: "inkling-2-mini.basalt.256k" }, new Map([["inkling-2-mini.basalt.256k", "inkling"]]));
  assert.match(html, />inkling<\/td>/);
});

test("requestRow marks the model with the alias colour, as the Fleet's table does", () => {
  setAliases(["glimmer", "inkling"]);
  const html = requestRow({ ...OK, deployment: "inkling-2-mini.basalt.256k" }, new Map([["inkling-2-mini.basalt.256k", "inkling"]]));
  assert.match(html, /<td class="c-model"><i class="sw round" style="background:var\(--series-coder\)"><\/i>inkling<\/td>/);
  setAliases([]);
});

test("requestRow marks errors and cancellations and shows an em dash without a measurement", () => {
  const err = requestRow({ ...OK, id: 8, outcome: "error", decode_tps: 0, ttft_ms: 0 });
  assert.match(err, /<span class="outcome bad">Error<\/span>/);
  assert.equal((err.match(/—/g) || []).length, 2);
  assert.equal((err.match(/ nm"/g) || []).length, 2);
  const cancelled = requestRow({ ...OK, id: 9, outcome: "cancelled" });
  assert.match(cancelled, /<span class="outcome muted">Cancelled<\/span>/);
});

test("requestRow names the HTTP status of a failure", () => {
  assert.match(requestRow({ ...OK, outcome: "error", status: 409 }), /<span class="outcome bad">Error 409<\/span>/);
  assert.match(requestRow({ ...OK, outcome: "error", status: 200 }), /<span class="outcome bad">Error<\/span>/);
});

test("requestRow tags a Pool with its reason and shows the effort level", () => {
  const html = requestRow({ ...OK, pool: "auto", pool_reason: "ready", pool_why: "5h quota 40%", effort: "high" });
  assert.match(html, /<td class="c-pool"><a class="poolref" href="#view=pools&amp;pool=auto" title="auto: already loaded: 5h quota 40%">auto<\/a><span class="pwhy">loaded<\/span><\/td>/);
  assert.match(html, /<td class="c-model"><i class="sw round"[^>]*><\/i>inkling <span class="tag q">high<\/span><\/td>/);
});

test("requestRow escapes client and model text", () => {
  const html = requestRow({ ...OK, client: "<img onerror=x>", deployment: "a&b" });
  assert.doesNotMatch(html, /<img/);
  assert.match(html, /&lt;img onerror=x&gt;/);
  assert.match(html, /<\/i>a&amp;b<\/td>/);
  assert.match(html, /title="&lt;img onerror=x&gt;"/);
});

test("requestRow with a host adds a Host cell, shows the Pool and effort, and takes the Host's corrected time and alias", () => {
  const html = requestRow(
    { ...OK, effort: "high", pool: "auto", pool_reason: "context", outcome: "error", status: 503 },
    undefined,
    { host: "vicuna", time: Date.parse(AT) / 1000 + 60, model: "inkling", color: "var(--c1)" },
  );
  assert.match(html, /<td class="c-host"><span class="chip">vicuna<\/span><\/td>/);
  assert.match(html, /<td class="c-model"><i class="sw round" style="background:var\(--c1\)"><\/i>inkling <span class="tag q">high<\/span><\/td>/);
  assert.match(html, /<td class="c-pool"><a class="poolref" href="#view=pools&amp;pool=auto" title="auto: most context">auto<\/a><span class="pwhy">most context<\/span><\/td>/);
  assert.match(html, /Error 503/);
  assert.equal(requestRow(OK).includes("c-host"), false);
});

test("a request a peer forwarded says who asked and through which Host, and its full name stays in the title", () => {
  assert.deepEqual(clientLabel("peer-vicuna/omp"), { name: "omp", via: "vicuna" });
  assert.deepEqual(clientLabel("claude-code"), { name: "claude-code", via: "" });
  const html = requestRow({ ...OK, client: "peer-vicuna/omp" });
  assert.match(html, /<td class="c-client" title="peer-vicuna\/omp">omp <span class="via">via vicuna<\/span><\/td>/);
});

test("a Provider call shows its model with the plan it went through, an open mark and no decode speed", () => {
  assert.deepEqual(providerName("max:claude-sonnet-5-5"), { model: "claude-sonnet-5-5", via: "max", plan: true });
  assert.deepEqual(providerName("anthropic/claude-opus-5-5"), { model: "claude-opus-5-5", via: "anthropic", plan: false });
  const call = { ...OK, api: "provider", deployment: "", recipe: "max:claude-sonnet-5-5", decode_tps: 0 };
  const html = requestRow(call, undefined, { host: "dev", model: call.recipe });
  assert.match(html, /<td class="c-model"><i class="sw round hollow"[^>]*><\/i>claude-sonnet-5-5 <span class="chip" title="through plan max">max<\/span><\/td>/);
  assert.match(html, /<td class="c-tps r nm" title="A Provider call has no decode speed[^"]*">—<\/td>/);
});

test("a row with a key has a button that opens it to the id, the Pool's decision and the speeds", () => {
  const r = { ...OK, request_id: "req_abc", pool: "auto", pool_reason: "first", pool_why: "plan max: on Pace", prefill_tps: 2400 };
  const closed = requestRow(r, undefined, { host: "dev", key: "dev:7" });
  assert.match(closed, /<button type="button" class="rowbtn" data-open="dev:7" aria-expanded="false"/);
  assert.doesNotMatch(closed, /req-detail/);
  const open = requestRow(r, undefined, { host: "dev", key: "dev:7", open: true });
  assert.match(open, /aria-expanded="true"/);
  assert.match(open, /<tr class="req-detail"><td colspan="10">/);
  assert.match(open, /Request ID<\/dt><dd class="mono sel">req_abc/);
  assert.match(open, /Pool<\/dt><dd>auto · first that fits · plan max: on Pace/);
  assert.match(open, /prefill 2,400 tok\/s · decode 42\.3 tok\/s · TTFT 0\.50 s · 9\.0 s in all/);
  assert.equal(requestRow(OK).includes("rowbtn"), false, "the single Host's table has no detail buttons");
});
