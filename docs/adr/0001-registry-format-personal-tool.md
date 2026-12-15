# Recipes in local-ai-registry's format; llamOS stays a personal tool

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

llamOS reads and writes recipes in [local-ai-registry](https://github.com/sybil-solutions/local-ai-registry)'s format
(cards, engine profiles, recipes, proofs, launches) instead of defining its own, so its catalogue can be imported and
recipes proven on our own Hosts can be published back. llamOS itself is not built on Local Studio's controller: it is our
own tool, because that controller never evicts a running engine and treats native engines (Basalt as a systemd unit) as
second-class, and both are central here.

## Considered options

- Own recipe format: rejected, a second standard for the same thing with no catalogue behind it.
- Contribute to Local Studio and the registry only: rejected, native engines, switching and owned telemetry would fight
  its design.

## Consequences (partly superseded by [0016](0016-registry-is-shared-cookbook-is-yours.md))

Our recipes live in a small private Cookbook repo with the Registry's layout, not in a fork of the Registry: drafts,
native engine profiles and recipes never meant for publication stay ours, the Registry's catalogue is merged in when read,
and publishing copies one proven recipe into a Registry fork and opens the pull request.
