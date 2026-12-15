// What to do after a start fails, in the web UI's words. The server sends the failure's next step as data (the "hint"
// of the error reply: its kind and what it is about) next to the text the CLI prints, which names vesta commands; here
// the same step is a button where the UI has one (Start anyway, Release the cards) or a sentence that names a button.
import { installOn, postOn } from "./api.js";
import { unitLabel } from "./format.js";

// plainError drops what an error from Start or Stop already says around it: the "start <name>: " vesta puts on every
// failure and a second "<name>: " the executor adds. The toast names the model itself.
export function plainError(message) {
  const m = /^(?:start|stop) (\S+): /.exec(message);
  if (!m) return message;
  const rest = message.slice(m[0].length);
  return rest.startsWith(`${m[1]}: `) ? rest.slice(m[1].length + 2) : rest;
}

// installWords says what a running or ended install is doing, from the status of GET /install.
export function installWords(st) {
  if (!st) return "";
  if (st.phase === "failed") return `Install failed: ${st.error || "no reason given"}`;
  if (st.phase === "done") return "Installed";
  return {
    fetching: "Downloading the weights…",
    pulling: "Pulling the engine image…",
    building: "Building the engine…",
    preparing: "Preparing the model…",
  }[st.phase] || "Installing…";
}

// NO_READING is the doctor's wording for a card whose memory cannot be read: what a start says instead of a verdict
// on a card of "0.0 GiB".
const NO_READING = "This Host's GPU memory cannot be read, so Vesta cannot tell whether the model fits. `vesta doctor` says why";

// unreadCard says whether a card-contested reason is about a card with no memory reading ("0.0 GiB free of 0.0 GiB").
const unreadCard = (reason) => /\b0\.0 GiB\b/.test(reason);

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
  if (hint?.kind === "no-gpu-sample" || (hint?.kind === "card-contested" && unreadCard(reason))) {
    return { message: `${NO_READING}.`, action: { label: "Start anyway", path: "/up", body: { model, force: true } } };
  }
  if (hint?.kind === "not-installed") {
    return { message: `${sentence}.`, action: { label: "Install and start", path: "/install", body: { model: hint.recipe || model } } };
  }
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
    case "/install":
      return { busy: `Installing ${model}${on}…`, done: `${model}${on} is running` };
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
      if (action.path === "/install") await installAndStart(peer, action.body.model, model);
      else await postOn(peer, action.path, action.body);
      if (words.done) notify(words.done);
    } catch (e) {
      reportStartFailure({ notify, fail }, e, model, peer);
    }
  };
  fail(text, { label: action.label, run });
}

// installAndStart installs recipe on peer and starts model there: the step of a start that was refused because the
// recipe is not installed. A failed install throws its reason.
async function installAndStart(peer, recipe, model) {
  const st = await installOn(peer, recipe);
  if (st.phase === "failed") throw new Error(installWords(st));
  await postOn(peer, "/up", { model });
}
