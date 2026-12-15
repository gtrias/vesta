import { test } from "node:test";
import assert from "node:assert/strict";
import { agoText, buildHash, hostNote, pageHead, parseHash, statusText, titleOf, toneOf, unknownHostNote } from "../assets/hosts.js";
import { hostPath } from "../assets/api.js";

test("parseHash reads the Host, the view, the model, the sort, pairing codes and the old view links", () => {
  const nav = { model: "", sort: "", pool: "" };
  assert.deepEqual(parseHash("#host=vicuna&view=models"), { host: "vicuna", view: "models", code: "", ...nav });
  assert.deepEqual(parseHash("#host=vicuna&view=roles"), { host: "vicuna", view: "roles", code: "", ...nav });
  assert.deepEqual(parseHash("#host=vicuna&view=bogus"), { host: "vicuna", view: "telemetry", code: "", ...nav });
  assert.deepEqual(parseHash("#host=vicuna"), { host: "vicuna", view: "telemetry", code: "", ...nav });
  assert.deepEqual(parseHash("#models"), { host: "", view: "models", code: "", ...nav });
  assert.deepEqual(parseHash("#profiles"), { host: "", view: "models", code: "", ...nav });
  assert.deepEqual(parseHash("#code=abc"), { host: "", view: "telemetry", code: "abc", ...nav });
  assert.deepEqual(parseHash(""), { host: "", view: "telemetry", code: "", ...nav });
  assert.deepEqual(parseHash("#view=models&model=glimmer-9b&sort=fastest"),
    { host: "", view: "models", code: "", model: "glimmer-9b", sort: "fastest", pool: "" });
  assert.deepEqual(parseHash("#view=pools&pool=auto"), { host: "", view: "pools", code: "", model: "", sort: "", pool: "auto" });
  assert.equal(parseHash("#view=models&sort=loudest").sort, "", "an unknown sort is ignored");
  assert.equal(parseHash("#view=models&model=a%2Fb%20c").model, "a/b c");
});

test("buildHash round-trips and leaves this Host's Telemetry bare", () => {
  assert.equal(buildHash("", "telemetry"), "");
  assert.equal(buildHash("", "models"), "#view=models");
  assert.equal(buildHash("vicuna", "models"), "#host=vicuna&view=models");
  assert.equal(buildHash("", "roles"), "#view=roles");
  assert.equal(buildHash("vicuna", "exams"), "#host=vicuna&view=exams");
  assert.equal(parseHash("#view=exams").view, "exams");
  assert.equal(titleOf("exams", "alpaca"), "Exams · alpaca · vesta");
  assert.equal(buildHash("", "pools"), "#view=pools");
  assert.equal(buildHash("vicuna", "pools", { pool: "auto" }), "#host=vicuna&view=pools&pool=auto");
  assert.equal(buildHash("", "roles", { pool: "auto" }), "#view=roles", "only the Pools view names a Pool");
  assert.deepEqual(parseHash(buildHash("vicuna", "roles")), { host: "vicuna", view: "roles", code: "", model: "", sort: "", pool: "" });
  assert.deepEqual(parseHash(buildHash("vicuna", "telemetry")), { host: "vicuna", view: "telemetry", code: "", model: "", sort: "", pool: "" });
});

test("buildHash names the model and sort on the Models view only, and parseHash reads them back", () => {
  const nav = { model: "glimmer-9b", sort: "fastest" };
  assert.equal(buildHash("", "models", nav), "#view=models&model=glimmer-9b&sort=fastest");
  assert.equal(buildHash("vicuna", "models", nav), "#host=vicuna&view=models&model=glimmer-9b&sort=fastest");
  assert.equal(buildHash("", "models", { model: "", sort: "smartest" }), "#view=models&sort=smartest");
  assert.equal(buildHash("", "roles", nav), "#view=roles");
  assert.equal(buildHash("", "telemetry", nav), "");
  for (const model of ["glimmer-9b", "org/model name", "a&b=c#d", "100%"]) {
    for (const host of ["", "fleet", "vicuna"]) {
      const got = parseHash(buildHash(host, "models", { model, sort: "used" }));
      assert.deepEqual(got, { host, view: "models", code: "", model, sort: "used", pool: "" });
    }
  }
});

test("titleOf names the view, then the Host", () => {
  assert.equal(titleOf("models", "alpaca"), "Models · alpaca · vesta");
  assert.equal(titleOf("roles", "vicuna"), "Roles · vicuna · vesta");
  assert.equal(titleOf("telemetry", "fleet"), "Telemetry · Fleet · vesta");
  assert.equal(titleOf("telemetry", ""), "Telemetry · vesta");
  assert.equal(titleOf("bogus", "dev"), "Telemetry · dev · vesta");
});

test("hostPath sends a peer's calls through this Host, but never pairing or the Host list", () => {
  assert.equal(hostPath("", "/status"), "/status");
  assert.equal(hostPath("vicuna", "/requests?limit=200"), "/hosts/vicuna/requests?limit=200");
  assert.equal(hostPath("vicuna", "/hosts"), "/hosts");
  assert.equal(hostPath("vicuna", "/pair"), "/pair");
  assert.equal(hostPath("a b", "/stream"), "/hosts/a%20b/stream");
});

test("statusText says each status in words, and who the page goes through", () => {
  const self = { name: "alpaca", self: true, status: "ok" };
  const cube = { name: "vicuna", status: "ok" };
  assert.equal(statusText(self, "alpaca", "alpaca", false), "This Host");
  assert.equal(statusText(cube, "vicuna", "alpaca", false), "via alpaca");
  assert.equal(statusText(cube, "alpaca", "alpaca", false), "Online");
  assert.equal(statusText(cube, "vicuna", "alpaca", true), "Connecting…");
  assert.equal(statusText({ ...cube, status: "unreachable" }, "", "alpaca", false), "No answer");
  assert.equal(statusText({ ...cube, status: "outdated" }, "", "alpaca", false), "Older vesta");
  assert.equal(statusText({ ...cube, status: "refused" }, "", "alpaca", false), "Key refused");
  assert.equal(toneOf({ status: "unreachable" }, false), "bad");
  assert.equal(toneOf({ status: "ok" }, true), "info");
});

test("agoText says when a peer last answered", () => {
  const now = Date.parse("2026-12-02T14:20:00Z");
  assert.match(agoText("2026-12-02T14:02:00Z", now), /18 min ago\. Models on it may still be running\.$/);
  assert.match(agoText("2026-12-02T14:19:50Z", now), /just now/);
  assert.equal(agoText(null, now), "It has not answered since vesta started on this Host.");
});

test("unknownHostNote says a Fleet of one has no other Hosts, and names any other unknown Host", () => {
  assert.equal(unknownHostNote("fleet", "alpaca"), "No other Hosts yet; showing alpaca");
  assert.equal(unknownHostNote("kelyzzz", "alpaca"), "kelyzzz is not in this Fleet; showing alpaca");
  assert.equal(unknownHostNote("kelyzzz", ""), "kelyzzz is not in this Fleet; showing this Host");
});

test("hostNote tells a lone Host how to add another and Fleet's Models and Roles whose Host they work from", () => {
  const one = [{ name: "a", self: true }];
  const two = [...one, { name: "b" }];
  assert.match(hostNote(one, "", "telemetry", "a"), /Only this Host\. .*vesta host add NAME.* adds another\./);
  assert.match(hostNote(one, "", "models", "a"), /Only this Host/);
  assert.equal(hostNote(two, "", "models", "a"), "");
  assert.equal(hostNote(two, "fleet", "telemetry", "a"), "");
  for (const view of ["models", "roles", "exams"]) assert.match(hostNote(two, "fleet", view, "a"), /Models, Roles and Exams work from a here/);
  assert.match(hostNote(two, "fleet", "models", "<b>"), /from &lt;b&gt; here/);
  assert.equal(hostNote([], "", "telemetry", ""), "");
});

test("pageHead names the view and the Host on screen", () => {
  assert.deepEqual(pageHead("models", "", "alpaca"), { kicker: "alpaca · This host", title: "Models" });
  assert.deepEqual(pageHead("roles", "alpaca", "alpaca"), { kicker: "alpaca · This host", title: "Roles" });
  assert.deepEqual(pageHead("telemetry", "vicuna", "alpaca"), { kicker: "vicuna", title: "Telemetry" });
  assert.deepEqual(pageHead("telemetry", "fleet", "alpaca"), { kicker: "Fleet", title: "Telemetry" });
  assert.deepEqual(pageHead("bogus", "", ""), { kicker: "", title: "Telemetry" });
});
