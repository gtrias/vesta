# The project is called Vesta

llamOS is now Vesta, and its CLI `llos` is now `vesta`. Vesta is the Roman goddess of the shared hearth, whose flame
the Vestals kept: one fire in one place that every household drew on. That is the product's promise: the models stay
on your own machines and every coding tool draws on them, instead of each tool running its own server. The name
replaced llamOS after a search that went through bathhouse workers (Sansuke, Kamaji), biology, geology, irrigation
(Sequier, Zanjero) and fiction (kata p5c6); Genar chose it on 2026-12-09.

The change is one cutover (kata pm3z): every name
a process or a file holds changes in one release, and no second name is served "for compatibility". The binary, the
Go module, the XDG directories, the systemd unit, the endpoint routes `/v1/vesta/*` and the `X-Vesta-*` headers, the
`vesta` provider every Harness is given, the Codex profiles, the omp extension, the Cookbook's `vesta/` directory
and the run and store markers all take the new name.

## Considered options

- Serve both names for a release (`/v1/llamos` and `/v1/vesta`, both Cookbook directories): Hosts could move on
  different days, at the price of every contract written twice and a second release to remove it. Three Hosts owned
  by one person do not need that.
- Rename the product and keep the identifiers (`llos`, `llamos`): no migration, but the CLI, the files and every
  Harness config would name a product that no longer exists.

## Consequences

- A Host still on `llos` cannot talk to one on `vesta`: the peer answers 404, which `peerapi.Classify` already files as
  outdated. Each Host moves once with `vesta migrate` (README, "Move a Host from llamOS"), which journals its steps and
  can undo them; it and the Harness cleanup of the old names (`internal/clients/oldnames.go`) are removed once every
  Host has moved.
- Old names stay where they are history, not contracts: omp's sessions and quota rows from before the rename name the
  provider `llamos`, so `audition.IsLocal` knows both; ADRs, specs and plans keep the name they were written with; the
  Docker image `genartr/llamos-oculus`, the OpenDesign project and the kata project keep theirs.
- VESTA is a registered mark in software classes in the EU (BY DEMES S.L., EUIPO 019194915, IT consulting and
  development) and in the US (Hypemarks, cloud database software; Motorola Solutions, emergency call software), among
  others in other fields (search of 2026-12-09, not legal advice). The project stays personal and open source and uses
  the name without registering it; a commercial product would need a lawyer's search first.
- The landing moves to https://getvesta.app/ (Cloudflare Pages project `getvesta`); `vesta.pages.dev` belongs to
  someone else, and the old `llamos.pages.dev` redirects to the new domain.
