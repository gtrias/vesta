# Security policy

## What Vesta can do on your machine

Vesta is a control plane that runs with your user's privileges on Hosts with GPUs. Take that into account when you
report, and when you decide how to run it:

- **It opens ports.** `vesta serve` listens on the addresses in `host.json`'s `listen` (port 7700 by default) for the
  OpenAI- and Anthropic-compatible endpoint and the web UI at `/ui/`, and on a unix control socket. Container engines
  publish on 127.0.0.1 (from port 18200). Clients authenticate with keys; Hosts in a Fleet with peer tokens. There is no
  TLS: it relies on a private network (a tailnet or a LAN), so do not expose port 7700 on a public interface.
- **It starts processes and containers.** It runs engines (natively or through `docker run`) and downloads engine builds,
  container images and model weights, checking pins and digests where a recipe gives them. The image allowlist
  (`images.allow`) and the Cookbook's recipes decide what may start; a Cookbook or a Registry you point it at is code it
  will run.
- **It can unload or stop other services** on the Host (`yield`, adopted services) and drive its GPUs, and it writes the
  configuration files of coding agents (Harnesses) and keys under `~/.config/vesta`.
- **It forwards requests to peer Hosts over SSH and HTTP** and holds their tokens.

A vulnerability that lets someone without a key use the endpoint, the control socket or the web UI; read or leak a key or
a token; run a command, an image or a file the Host's owner did not approve; or escape the loopback-only engines is
in scope. Running a malicious Cookbook or recipe you chose yourself is not a vulnerability, but a way to get Vesta to run
one without your choosing is.

## Supported versions

Only the latest commit of `main` is supported; there are no release branches.

## Reporting a vulnerability

Please report privately, not in a public issue, discussion or pull request.

Use GitHub's private vulnerability reporting: open the repository's **Security** tab, choose **Report a vulnerability**
and fill in the advisory form. Include what you found, the Vesta commit (`vesta version`), how it runs (the listen
addresses, whether the endpoint is exposed beyond loopback), steps or a proof of concept, and the impact you see. Remove
real keys and tokens first.

This is a personal project, maintained by one person in spare time. I aim to answer within a week, and to follow with a fix, or
a decision not to fix with the reasons, as soon as it can be done. A confirmed issue is fixed on `main` first and
disclosed through a GitHub security advisory, crediting you if you want. Please give a reasonable time to fix before
publishing.
