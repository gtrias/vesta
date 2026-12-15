# Product

## Register

product

## Users
The owner of a few GPU Hosts at home (an RTX 5090 gaming PC, a 3090 box, a laptop) who runs local models daily and
points coding agents (omp, Claude Code, OpenCode, Pi, Codex, Hermes Agent) at them. He opens the web UI from a desktop browser, a
phone, or a Steam Deck on the couch: to see what holds the card, start or switch a model, free the GPU for a game,
check speed and VRAM, pick and tune the next recipe. Secondary: self-hosting developers who find Vesta and distrust
marketing.

## Product Purpose
Vesta is a personal control plane for local AI models on your own Hosts: one Go binary, `vesta`, with a CLI, a server
per Host, an OpenAI- and Anthropic-compatible endpoint that serves the whole Fleet, and a web UI. It knows the machines, the engines
and the Recipes that work on them, and owns the record of what ran and how fast. Success: a glance answers "what is
running, where, how fast, and can I run that other model here", and one tap acts on it.

## Brand Personality
Precise, calm, honest. Engineer to engineer: real commands, real numbers, honest status, short sentences. Dense but
readable, like btop or nvtop; quiet and exact, like Linear. A daily tool, not a showcase.

## Anti-references
- Marketing chrome in the app: hero sections, logos, illustrations, onboarding fluff.
- Hype words: "revolutionary", "seamless", "unleash", "supercharge".
- Fake proof: invented numbers, testimonials, logos, star counts, pricing.
- The SaaS hero-metric layout: big number, small label, gradient accent.
- Identical card grids.
- Information only reachable by hover.

## Design Principles
- Real data or nothing: every number shown is measured or comes from a named source (measured, lab proof, estimate),
  and the UI says which.
- Glanceable first: state, VRAM and speed readable from the couch at arm's length; detail on demand.
- Say why, not just no: a recipe that cannot run says what it lacks (cards, RAM, disk, not installed).
- The UI acts on the same model as the CLI: same vocabulary (Host, Deployment, Recipe, Alias, Fleet), same verdicts.
- The landing page keeps jargon off: "machine" is its plain word for hardware, and it says once, in the Fleet section, that a machine running `vesta serve` is a Host. Pool appears once, linked to the docs. Screenshots are captioned for what they show, never for how they were made ("demo data", "fixture").
- Calm under failure: errors and games taking the GPU are normal states, shown plainly, never alarming.

## Accessibility & Inclusion
WCAG 2.2 AA. Touch targets at least 44 px (Steam Deck). No hover-only information: every tooltip also works on tap.
Respect prefers-reduced-motion and prefers-color-scheme. Tabular figures for numbers. Color is never the only signal
(state also has text or shape).
