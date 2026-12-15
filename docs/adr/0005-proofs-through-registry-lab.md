# Proofs run through the Registry's own lab

*Written when the project was called llamOS: where this page says llamOS or `llos`, read Vesta or `vesta` ([ADR 0014](0014-the-project-is-called-vesta.md)).*

`llos prove` does not implement the gates. It brings the Deployment up through the Executor and runs the Registry's
`lab/lab.py try --on endpoint` against it, so a proof made on our Hosts is the same proof the Registry accepts (`on: owner`)
and follows the Registry when its gates change. Each Host therefore needs Python and a read-only Registry clone. llamOS adds
what the lab cannot see: the Events and Samples recorded while the gates run (peak card memory, RAM, load time) feed Fit.

## Considered options

- Gates rewritten in Go: no Python, but proofs that drift from the Registry's and stop being publishable, a second
  standard again.
