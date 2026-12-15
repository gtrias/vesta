// Package exam builds Exams: fixed sets of Exercises mined from a repo's merged commits, each verified, frozen by a
// content hash and kept in the Cookbook (vesta/exams/<name>/). An Exercise is a repo at a parent commit, the
// instructions the merge stated, the merged diff (the reference, never shown to a candidate) and, when the merge
// changed tests, a check that fails at the parent with those tests applied and passes at the merge. The Probe is the
// one-minute scripted tool-call check that gates an Exam: it asks a model through the endpoint for 20 single turns and
// reports tool-call accuracy and silent stops. Grading runs an Exercise's check on an Attempt's diff, or has a judge of
// another family answer accept, partial or fail, and lists the Attempts a human should look at.
package exam
