// What to do after a start fails, in the web UI's words. The server sends the failure's next step as data (the "hint"
// of the error reply: its kind and what it is about) next to the text the CLI prints, which names vesta commands; here
// the same step is a button where the UI has one (Start anyway, Release the cards) or a sentence that names a button.
import { postOn } from "./api.js";
import { unitLabel } from "./format.js";

// plainError drops what an error from Start or Stop already says around it: the "start <name>: " vesta puts on every
// failure and a second "<name>: " the executor adds. The toast names the model itself.
export function plainError(message) {
  const m = /^(?:start|stop) (\S+): /.exec(message);
  if (!m) return message;
  const rest = message.slice(m[0].length);
  return rest.startsWith(`${m[1]}: `) ? rest.slice(m[1].length + 2) : rest;
}

// FORCE_KINDS are the kinds a forced start gets past, for a daemon older than the hint's "force" field.
const FORCE_KINDS = new Set(["no-room", "card-contested", "no-gpu-sample", "oom"]);

// forces says whether a start with force gets past hint: the daemon's own "force" when it sends one.
function forces(hint) {
  return hint?.force ?? FORCE_KINDS.has(hint?.kind);
}

// startFailure says how to show err, an ApiError from POST /up for model: {message, action}. action is null, or the
// call its button makes: {label, path, body}. An error without a hint, or of a kind the UI has no step for, keeps the
// server's text (without the "start X:" around it).
export function startFailure(err, model) {
  const hint = err?.hint;
  const reason = hint?.reason ?? "";
  const sentence = reason.charAt(0).toUpperCase() + reason.slice(1);
  if (reason && forces(hint)) {
    return { message: `${sentence}.`, action: { label: "Start anyway", path: "/up", body: { model, force: true } } };
  }
  switch (hint?.kind) {
    case "image":
      return { message: `${sentence}.`, action: { label: "Start anyway", path: "/up", body: { model, allow_image: true } } };
    case "held":
      return { message: `${sentence}.`, action: { label: "Release the cards", path: "/free", body: { release: true } } };
    case "kept":
      return { message: `${sentence}.`, action: { label: `Unpin ${unitLabel(hint.unit)}`, path: "/keep", body: { unit: hint.unit, release: true } } };
    case "gpu-unusable":
      return { message: `The GPU driver does not work: ${reason}.`, action: null };
    case "retry":
      return { message: `${reason}. Press Start to try again.`, action: null };
    case "stuck":
      return { message: `${reason}. Press Stop to try again.`, action: null };
  }
  return { message: plainError(err?.message ?? ""), action: null };
}

// runWords gives a retry action's toast words: busy while it runs, done once it has run ("" for none).
export function runWords(action, model, on) {
  switch (action.path) {
    case "/free":
      return { busy: `Releasing the cards${on}…`, done: `GPU released${on}` };
    case "/keep": {
      const unit = unitLabel(action.body.unit);
      return { busy: `Unpinning ${unit}${on}…`, done: `${unit} unpinned${on}` };
    }
    default:
      return { busy: `Starting ${model}${on} anyway…`, done: "" };
  }
}

// reportStartFailure toasts err, a failed start of model on peer ("" for this Host, else the Host's name), with the
// button its hint calls for. notify and fail are the toast's two functions, (message, action) with action as
// {label, run}: the refusal is a failure, a forced start under way and its success are news. A button's own failure is
// reported the same way, so a forced start that fails again offers what that failure offers.
export function reportStartFailure({ notify, fail }, err, model, peer) {
  const on = peer ? ` on ${peer}` : "";
  const { message, action } = startFailure(err, model);
  const text = `${model}${on}: ${message}`;
  if (!action) {
    fail(text);
    return;
  }
  const run = async () => {
    const words = runWords(action, model, on);
    notify(words.busy);
    try {
      await postOn(peer, action.path, action.body);
      if (words.done) notify(words.done);
    } catch (e) {
      reportStartFailure({ notify, fail }, e, model, peer);
    }
  };
  fail(text, { label: action.label, run });
}
