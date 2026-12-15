# Move a Host from llamOS

Vesta was called llamOS (its command `llos`, its service `llos.service`) until 2026-12-09
([ADR 0014](adr/0014-the-project-is-called-vesta.md)). This note is for a Host that still runs the old name; a new Host
never needs it, and the public documentation does not carry it. `vesta migrate` is the command that does the work, and
`vesta clients rename-roles` fixes the shared omp config afterwards.

Once per Host, the first time it gets a `vesta` build. The new build reads only the new names: the
`vesta/` directory of the Cookbook, `/v1/vesta/*` from peers, `~/.config/vesta`. A Host still on `llos` shows as
outdated in `vesta host ls` until it moves. Move together the Hosts that share omp's `config.yml` (through Syncthing,
say), since step 6 rewrites that one file.

1. Make sure nothing that should keep running is up: stopping the service drains every Deployment.
2. `systemctl --user disable --now llos.service`.
3. Put the new binary at `~/.local/bin/vesta`, then `vesta migrate --dry-run` and `vesta migrate`.
4. `vesta service install` writes the unit and starts it.
5. The Cookbook: on the first Host to move, commit `git mv llamos vesta` and push; on each later one, `git pull` its
   clone as it moves. Until a Host's clone has that commit, its `vesta serve` finds no aliases, dialects or Pools there;
   a Host still on `llos` finds none in the new commit and keeps its last good Catalog.
6. `vesta clients sync`, then `vesta clients check`. On the second Host that shares `config.yml`, `vesta clients
   rename-roles` rewrites it.
7. Anything that starts a Harness by the old names needs the new ones: `claude --settings
   ~/.config/vesta/claude-code.settings.json`, `codex --profile vesta` (`vesta-<alias>`).

Back: `systemctl --user disable --now vesta.service`, `vesta migrate --reverse`, `systemctl --user enable --now
llos.service` (the `llos` binary stays in `~/.local/bin`), `llos clients sync`, and revert the Cookbook commit once no
Host runs `vesta`.
