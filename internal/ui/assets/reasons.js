// Plain words for the short codes the API sends: why a Pool chose a member (the requests table) and what a Plan's
// state does to its models (the Roles view). Pure, for jstest. A code it does not know is shown as it came.

// POOL_REASONS are the reasons a Pool chose a member of a request (telemetry's pool_reason).
export const POOL_REASONS = {
  ready: "already loaded",
  first: "first that fits",
  context: "most context",
};

// POOL_SHORT are the same reasons in a word or two, for the requests table's narrow Pool column.
const POOL_SHORT = { ready: "loaded", first: "first fit", context: "most context" };

// EFFECTS are what a Plan's quota state does to its models (internal/quota's Effect constants).
export const EFFECTS = {
  none: "nothing moves",
  first: "behind Pace, so it goes first",
  "give-way": "ahead of Pace, so it goes last",
  out: "out of quota",
};

// poolReasonText is a Pool request's reason in words, "already loaded"; a code it does not know is returned as is.
export function poolReasonText(reason) {
  return POOL_REASONS[reason] ?? reason;
}

// poolReasonShort is poolReasonText in a word or two; a code it does not know is returned as is.
export function poolReasonShort(reason) {
  return POOL_SHORT[reason] ?? reason;
}

// poolTag is the text of a request's Pool tag: "auto · already loaded", or just the Pool when it gave no reason.
export function poolTag(pool, reason) {
  return reason ? `${pool} · ${poolReasonText(reason)}` : pool;
}

// effectText is a Plan effect in words; text that is not a code (a sentence from the server) is returned as is.
export function effectText(why) {
  return EFFECTS[why] ?? why;
}

// memberName names a Pool member the way the Harness names models: "claude:claude-opus-4-5" (Plan:model) reads
// "claude-opus-4-5"; an Alias has no Plan and stays as it is.
export function memberName(member) {
  const i = member.indexOf(":");
  return i < 0 ? member : member.slice(i + 1);
}

// skipText is the chip for a member the Strategies dropped: "Skipped claude-opus-4-5: ahead of Pace, so it goes last".
export function skipText(skip) {
  return `Skipped ${memberName(skip.member)}: ${effectText(skip.why)}`;
}

// EXAM_STATUS are the words for what an Exam says of a model against its Role's bar: passed or failed it, none to
// judge by (missing), a report the Exam or the model's launch left behind (stale), or the reference the others are
// compared with.
export const EXAM_STATUS = {
  passed: "exam passed",
  failed: "exam failed",
  missing: "exam missing",
  stale: "exam stale",
  reference: "exam reference",
};

// examStatusText is a status in words; a status it does not know is shown as it came.
export function examStatusText(status) {
  return EXAM_STATUS[status] || `exam ${status}`;
}

// examTone is the tag class of a status: a failed bar asks for a decision, a missing or stale report for a run, the
// rest is plain.
export function examTone(status) {
  if (status === "failed") return "need";
  if (status === "missing" || status === "stale") return "q";
  return "";
}
