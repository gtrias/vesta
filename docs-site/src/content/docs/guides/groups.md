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
- **One card.** A Group assumes the Host's one card; a Host with several does not place members on them.

Because each Deployment's own share is read per process, the web UI's memory bar and the Models view show every member's
VRAM, and what no Deployment holds stays "other". A Request served while another Deployment held the card is marked
`shared` in the Requests view: its speed is kept in a separate series (`shared_decode_tps` in `vesta metrics`), and
neither the model's speed, its measured peak nor Fit counts it. In a [Pool](/docs/guides/pools/), the first loaded member
in list order answers, so a Pool whose members are a Group never switches.
