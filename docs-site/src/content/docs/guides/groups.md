---
title: "Groups"
description: "Let chosen models stay loaded together on one card."
sidebar:
  order: 5
editUrl: false
---
A Host runs one Deployment at a time: a start for another model stops the one that holds the card. A Group is the one
exception, and only the Cookbook can make it. It lists models that may stay loaded together, in `vesta/groups.json`:

```json
{
  "chat-and-embed": {"members": ["inkling", "embed-small"], "headroom_mib": 1024}
}
```

Members are Aliases or recipes; `headroom_mib` is optional and 1024 when unset. A model is in at most one Group, and one
in no Group never shares. `vesta cookbook check` refuses an unknown member, a member in two Groups, an empty Group and a
negative headroom. ADR [0021](/docs/adr/0021-groups-let-deployments-share-a-card/) has the why.

- **Starting a member keeps the other live members** when the card has room for all of them, and loads beside them.
  When it does not, the member that has been idle longest stops first, then the next, only as far as needed; a member
  serving a request goes last.
- **Starting anything else drains everything**, as before: a model outside the Group, or a member of another Group. So do
  Games, a Keep, `vesta free` and `vesta down`.
- **Each member needs a measured peak.** What Vesta tells Berth (`--needs-mib`) to hold a member to is the peak card
  memory measured on this Host plus the headroom, so Berth refuses an overcommit instead of letting one engine starve
  another. A member never run alone on this Host starts alone, on the whole card, and records its peak; it cannot join live
  members until then, and a start that tries is refused with the hint `unmeasured`. To measure it:
  `vesta down`, `vesta up MODEL`, send it a request. `vesta up --force MODEL` starts it alone too. Samples taken beside
  other Deployments never count toward a peak.
- **A start that would overcommit is refused, and nothing is stopped.** When a member's need (peak plus headroom) is more
  than the card has free beyond the other processes, the start fails with a `card-contested` hint that names both numbers
  and the group's headroom; lower `headroom_mib`, stop what else holds the card, or `--force` to start it alone. Berth
  refuses a need beyond the whole card on its own.
- **Each member gets its own engine port.** Container members publish the host's `container_port` plus their position in
  the Group (the first member keeps it, the second takes the next one, and so on), since one port cannot be published twice;
  members that run host launches must listen on different ports, which `vesta cookbook check` verifies.
- **One card.** A Group assumes the Host's one card; a Host with several does not place members on them.

When the Group's members are drained (Free the GPU, a game, a claim), all of them stop. What comes back is what comes back
for a single model: after a claim ends, the member asked for last resumes, and the others load again when a request asks for
them; `vesta free --release` resumes nothing. A Keep refuses new starts and does not stop a member that already runs.

Because each Deployment's own share is read per process, the web UI's memory bar and the Models view show every member's
VRAM, and what no Deployment holds stays "other". A Request served while another Deployment held the card is marked
`shared` in the Requests view: its speed is kept in a separate series (`shared_decode_tps` in `vesta metrics`), and
neither the model's speed, its measured peak nor Fit counts it. In a [Pool](/docs/guides/pools/), the first loaded member
in list order answers, so a Pool whose members are a Group never switches.
