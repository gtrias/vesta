package exam

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"slices"

	"github.com/vestahq/vesta/internal/cookbook"
)

// LaunchDigest names the launch a candidate runs on: its recipe, engine and the launch's full pin, so a new quant or
// an engine bump changes it, and a saved report goes stale (Report.Stale). A candidate that is no Cookbook alias (a
// Provider model) has no launch and the digest names the model, with local false.
func LaunchDigest(cat *cookbook.Catalog, candidate string) (digest string, local bool, err error) {
	r, err := cat.Resolve(candidate, slices.Collect(maps.Keys(cat.Cards)))
	if err != nil {
		if errors.Is(err, cookbook.ErrNoRecipe) {
			return "model:" + candidate, false, nil
		}
		return "", false, err
	}
	pin, err := cat.PinOf(r.LaunchID())
	if err != nil {
		return "", false, err
	}
	sum := sha256.Sum256([]byte(r.ID + "\n" + r.Engine + "\n" + pin))
	return hex.EncodeToString(sum[:]), true, nil
}
