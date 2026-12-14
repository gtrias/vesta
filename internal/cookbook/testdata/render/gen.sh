#!/bin/sh
# Regenerates the render parity fixture from a local-ai-registry checkout: copies every template profile, the recipes
# listed in recipes.txt and their cards into tree/, and writes golden.json with lab.py render's output for each recipe,
# keyed by recipe id ("<card>/<file stem>").
#
#   internal/cookbook/testdata/render/gen.sh ~/.local/share/vesta/local-ai-registry
#
# ALL=1 renders every recipe of the checkout instead of recipes.txt's, skipping those lab.py cannot render, and OUT=DIR
# writes tree/ and golden.json there (scripts/registrydrift.sh uses both).
set -eu
reg=${1:?usage: gen.sh <local-ai-registry checkout>}
here=${OUT:-$(cd "$(dirname "$0")" && pwd)}
list=$(cd "$(dirname "$0")" && pwd)/recipes.txt
mkdir -p "$here"
rm -rf "$here/tree"
mkdir -p "$here/tree/engines"
cp "$reg"/registry/engines/*.json "$here/tree/engines/"
if [ -n "${ALL:-}" ] && [ -d "$reg/registry/launches" ]; then
	mkdir -p "$here/tree/launches"
	cp "$reg"/registry/launches/*.json "$here/tree/launches/"
fi
ALL=${ALL:-} python3 - "$reg" "$here" "$list" <<'PY'
import json, os, shutil, sys
from pathlib import Path

reg, here, listing = Path(sys.argv[1]), Path(sys.argv[2]), Path(sys.argv[3])
sys.path.insert(0, str(reg / "lab"))
import lab  # noqa: E402

golden = {}
if os.environ.get("ALL"):
    names = sorted(str(p.relative_to(reg / "registry")) for p in (reg / "registry" / "recipes").glob("*/*/*.json"))
else:
    names = listing.read_text().split()
for line in names:
    src = reg / "registry" / line
    dst = here / "tree" / line
    dst.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy(src, dst)
    recipe = json.loads(src.read_text())
    card = next((reg / "registry" / "cards").glob(f"*/{recipe['card']}.json"))
    card_dst = here / "tree" / "cards" / card.parent.name / card.name
    card_dst.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy(card, card_dst)
    try:
        golden[f"{src.parent.name}/{src.stem}"] = lab.render(recipe)
    except BaseException:
        if not os.environ.get("ALL"):
            raise
(here / "golden.json").write_text(json.dumps(golden, indent=1, sort_keys=True) + "\n")
PY
