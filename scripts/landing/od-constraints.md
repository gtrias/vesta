## Standing constraints for every Vesta landing run

Edit the existing `index.html` in this project in place; keep everything the brief does not mention as it is.

- Single static file, no build step, same design language: Zilla Slab for titles (the hero's second sentence in
  italic), Big Shoulders Display uppercase for labels, DM Sans for text; ink `#071d46`, persimmon `#fd5b08`, ivory
  `#f6f0df`. Images live in `assets/` and are the hero art and real screenshots: never redraw, retouch or replace
  a screenshot, never invent a new one; crops must stay honest. A screenshot has no title, label or note
  around it; the image itself is the link to its full-size file.
- Do not touch the text inside `<pre data-vesta-cmd="…">` blocks, any element with a `data-vesta` attribute, or the
  `<style id="vesta-vars">` element. They are rewritten from real `vesta` output by a script. You may move these
  elements as a whole, never retype them. New measured numbers go in new `data-vesta` fields only if the brief says so.
- Hosts are named after llama species: `alpaca` (RTX 5090 32 GB) and `vicuna` (RTX 3090 24 GB). Never use any other
  hostname or an IP address.
- The Vesta repo is private: no links to it, no `go install` line, no GitHub stars or repo badges, no install button.
- Link external projects where they are first mentioned in a section (Berth, Basalt, llama.cpp, vLLM, llama-swap,
  local-ai-registry, SQLite, Nix, the Harnesses); new ones need their real homepage.
- Keep the guided screenshot viewers keyboard-operable (`aria-pressed` buttons, `aria-live` caption, controls next
  to the image on narrow screens) and the terminal blocks focusable and scrollable inside themselves.
- No horizontal overflow at 320 and 390px, one `h1`, unique ids, resolving anchors, stable image dimensions.
- English, engineer to engineer, no hype words, no invented numbers, testimonials or logos, no em dashes, no
  exclamation marks. Use the project vocabulary: Host, Deployment, Recipe, Cookbook, Executor, Client, Harness,
  Dialect, Alias, Fit, Proof.
- Respect prefers-reduced-motion. Text contrast at WCAG AA against its real background.
- Do not ask clarifying questions. Record your choices in the HTML comment at the top, replacing notes that no longer
  apply.
