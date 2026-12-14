# Exams, not Auditions, are the evidence for a Pool member

Status: accepted

The Audition (blind pairwise judging of replayed single steps, 15 pairs, a human on every pair) was meant to be the
quality floor under a Pool: "membership is approval". In use it is too noisy and too laborious to carry a decision,
and a step that looks fine says little about whether a model finishes a task (TwinRouterBench). So the main evidence
becomes an **Exam**: a tool-call Probe, then Exercises built from the owner's merged commits, run end to end through
the same Harness with three Attempts each, graded by the Exercise's tests or a judge of another model family, reported
as completion rate, tool-call accuracy, silent stops, time and cost per solved task (failed Attempts included; a local
model costs no quota but GPU time)..

This changes the role the README gives the Audition. It stays, as an optional pairwise check for a Role that has no
Exercises or for two close candidates, and a Role keeps the old Audition warning until it has an Exam.

## Considered options

- Keep the Audition and add more pairs: more labour for the same single-step signal.
- A public coding benchmark: measures memorisation, not this owner's code or Harness.
- Online signals only (kata zbmd): the right check afterwards, but it needs a model to be live in a Pool to be measured.
  They calibrate the Exam instead.

## Consequences

- The Cookbook holds Exams and reports (`vesta/exams/`), which are private; the Registry gets none (ADR 0016).
- An Exam spends GPU time and, for the reference and the judge, possibly Plan quota; it goes through the existing
  give-way check.
- Membership stays a hand edit of the Pool (ADR 0013); the Exam only warns and advises at first.
