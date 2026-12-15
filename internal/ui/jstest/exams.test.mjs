import { test } from "node:test";
import assert from "node:assert/strict";
import { addBody, addProblem, addedHTML, examHTML, examSummary, formHTML, gradedText, repoOf, sourceText } from "../assets/exams.js";

const exam = {
  name: "main", version: 3, hash: "0123456789abcdef0123", built: "2026-12-14T10:00:00Z",
  exercises: [
    { id: "aaaaaaaaaaaa", repo: "vesta", kind: "fix", graded: "tests", source: "", heldout: false, title: "Fix the <b>greeting</b>", files: 2, lines: 30 },
    { id: "bbbbbbbbbbbb", repo: "web", kind: "docs", graded: "judge", source: "scratch", heldout: true, title: "Write the guide", files: 1, lines: 0 },
  ],
};

test("an Exam is summed up by version, hash and how its Exercises are graded", () => {
  assert.equal(examSummary(exam), "version 3 · 0123456789ab · 2 Exercises, 1 graded by tests");
  assert.equal(examSummary({ ...exam, exercises: [exam.exercises[0]] }), "version 3 · 0123456789ab · 1 Exercise, 1 graded by tests");
  assert.equal(gradedText("tests"), "Tests");
  assert.equal(gradedText("judge"), "Judge");
  assert.equal(sourceText(""), "Mined");
  assert.equal(sourceText("pr"), "Pull request");
});

test("an Exam's card escapes what the Exercises say and marks the held-out half", () => {
  const html = examHTML(exam);
  assert.match(html, /Fix the &lt;b&gt;greeting&lt;\/b&gt;/);
  assert.doesNotMatch(html, /<b>greeting/);
  assert.match(html, /held out/);
  assert.doesNotMatch(html, /data-add/, "one Exam is added to from the page's own button");
  assert.match(examHTML(exam, true), /data-add="main"/);
  assert.match(html, /Written by hand/);
});

const ok = { entry: "commit", exam: "main", repo: "/home/me/src/app", commit: "abc123", pr: "", base: "", task: "", reference: "", check: "" };

test("the form says what is missing before anything is sent", () => {
  assert.equal(addProblem(ok), null);
  assert.deepEqual(addProblem({ ...ok, exam: " " }).field, "exam");
  assert.equal(addProblem({ ...ok, exam: "My Exam" }).field, "exam");
  assert.equal(addProblem({ ...ok, repo: "src/app" }).field, "repo");
  assert.equal(addProblem({ ...ok, commit: "" }).field, "commit");
  assert.equal(addProblem({ ...ok, entry: "pr", pr: "x" }).field, "pr");
  assert.equal(addProblem({ ...ok, entry: "pr", pr: "#42" }), null);
  const task = { ...ok, entry: "task", base: "abc", task: "Do it" };
  assert.equal(addProblem(task), null);
  assert.equal(addProblem({ ...task, base: "" }).field, "base");
  assert.equal(addProblem({ ...task, task: "  " }).field, "task");
  assert.equal(addProblem({ ...task, check: "go test ./..." }).field, "reference", "a check needs the commit it must pass at");
  assert.equal(addProblem({ ...task, check: "go test ./...", reference: "def" }), null);
});

test("the body carries the fields of the chosen entry only", () => {
  assert.deepEqual(addBody({ ...ok, base: "zzz", task: "  Words  ", check: " go test ", kind: "fix" }), {
    exam: "main", repo: "/home/me/src/app", commit: "abc123", task: "Words", check: "go test", kind: "fix",
  });
  assert.deepEqual(addBody({ ...ok, entry: "pr", pr: "#42", commit: "ignored" }), { exam: "main", repo: "/home/me/src/app", pr: 42 });
  assert.deepEqual(addBody({ ...ok, entry: "task", base: " abc ", task: "Do it", reference: "def", kind: "nonsense", build: "make" }),
    { exam: "main", repo: "/home/me/src/app", base: "abc", reference: "def", task: "Do it", build: "make" });
});

test("what an add did is told with its version and what was verified, escaped", () => {
  const html = addedHTML({ exam: "main", version: 4, exercises: 3, id: "abc", graded: "tests", verified: ["builds at the base: go build ./...", "its check <fails>"], commit: "0123456789abcdef" });
  assert.match(html, /now version 4 with 3 Exercises/);
  assert.match(html, /Graded by tests/);
  assert.match(html, /its check &lt;fails&gt;/);
  assert.match(html, /0123456/);
  const judged = addedHTML({ exam: "main", version: 5, exercises: 4, id: "abc", graded: "judge", note: "check passes at the parent", verified: [] });
  assert.match(judged, /Graded by a judge: check passes at the parent/);
  assert.doesNotMatch(judged, /Verified/);
  assert.match(addedHTML({ exam: "main", version: 5, exercises: 4, id: "abc", graded: "judge", unchanged: true, verified: [] }), /already in main/);
});

test("the form offers the Exams that exist and starts at one entry point", () => {
  const html = formHTML([exam], "main", "task");
  assert.match(html, /<option value="main">/);
  assert.match(html, /value="task" checked/);
  assert.match(html, /data-for="commit" hidden/);
});

test("the form starts at the repository the Exam's newest Exercise came from", () => {
  const withPath = { ...exam, exercises: [{ ...exam.exercises[0], path: "/src/old" }, { ...exam.exercises[1], path: "/src/new" }] };
  assert.equal(repoOf([withPath], "main"), "/src/new");
  assert.equal(repoOf([withPath], "other"), "/src/new", "a new Exam starts at the first repository any Exam has");
  assert.equal(repoOf([exam], "main"), "");
  assert.match(formHTML([withPath], "main", "commit"), /id="ex-repo" class="pinput mono" value="\/src\/new"/);
});
