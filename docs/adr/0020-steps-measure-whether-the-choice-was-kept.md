# Steps measure whether Vesta's choice was kept

Vesta exists so that the owner stops choosing models by hand, and nothing told whether that worked. The omp extension
now reports every call it makes as a Step, with the Role it was made for and the Pool member Vesta chose for it, in a
`steps` table of its own; `vesta pools` and `GET /pools` derive from it, per Pool member over the window, overrides,
cancels, retries and errors, and per Role over 7 days the share of Steps that Vesta chose and the owner kept.

An override is a call on a model other than the Choice's while the main session is Vesta's to manage: the owner picked
one (`/model`, `--model`) or turned Vesta off (`/vesta off`). A report names the displaced Choice and the call stays out
of the member's use. A retry is a cancelled or failed Step whose Client began another Step of the same Role within a
minute of it. A Step is *kept* when a Pool chose it and it was not overridden, cancelled or retried; an error nobody
retried is kept, since it is the model's fault and `ERRORS` shows it.

## Considered options

- Columns on `requests` (role, override): a call to a Vesta model is a Request the endpoint already records, so the same
  call would be two rows, and every Provider and Pool count would have to learn to skip an override's.
- Detect retries by a step key from the extension (a hash of the session and the context length): omp's retry does not
  promise the same length, and the content must stay out; the time rule needs nothing from omp.
- Measure from the endpoint's Requests alone: it does not know the Role, and it never sees an override, which is the
  main signal.

## Consequences

- Only omp sessions with the extension make Steps; a Client that sends to a Pool directly has none, so its choices are
  unmeasured. Claude Code and Codex apply a recommendation by hand (ADR 0013) and are measured when they gain a way to
  report.
- A call that went to another model for a reason of omp's own (its fallback chain) reads as an override, as the
  extension already reads any model change of the main session as the owner's.
- Steps are kept like Requests; nothing prunes them yet.
