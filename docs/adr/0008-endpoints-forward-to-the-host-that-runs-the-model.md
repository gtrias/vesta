# Endpoints forward requests to the Host that runs the model

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

Every Host's endpoint serves the models of every Host in its Fleet. When a request names a model whose recipe targets
another Host's card, the local `llos` forwards it unchanged to that Host's endpoint, with a key that Host gave it. The
Host that runs the Deployment applies the Dialect and records the telemetry. A request that arrives with such a peer key
is served locally or refused, never forwarded again, so two Hosts whose Cookbooks disagree cannot bounce a request
between them. Which Host serves an alias is computed from the shared Cookbook and the cards each Host reported when it
joined, so listing the Fleet's models needs no network call. Harnesses talk only to the `llos` on their own Host.

## Considered options

- One provider per Host in each Harness config: the Harness picks the Host, so a role shared between Hosts (omp's
  `config.yml` is synced) breaks when a model moves, and every Harness needs a key on every Host.
- Discovery by the Harness from `/v1/models`: it loses the per-model facts llamOS writes (context, effort levels,
  vision), and the Harnesses do not support it alike.

## Consequences

This replaces ADR 0002's "Forwarding a request to another Host is left out for now". Hosts register with each other
through `llos host add <ssh-target>`, over SSH as ADR 0003 says; inference between Hosts goes over the endpoints on the
tailnet, with no TLS of its own. A Host whose Cookbook is behind answers 404 for an alias it does not know yet, so the
Cookbook has to be pulled on every Host.

## As built

`llos host add` does not install Berth or `llos` on the other Host, as ADR 0002 said it would: it expects both installed
and `llos serve` running on both Hosts. Installing stays with `llos host update`. Every change to the Fleet goes
through the running `serve`, which holds the client keys and the Fleet in memory.
