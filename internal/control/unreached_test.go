package control

import (
	"encoding/json"
	"testing"
)

func TestUnreachedDecodesAnOlderDaemonsBareNames(t *testing.T) {
	var reply PlansReply
	if err := json.Unmarshal([]byte(`{"unreachable":["guanaco",{"name":"dev-old","reason":"older vesta"}]}`), &reply); err != nil {
		t.Fatal(err)
	}
	if line := JoinUnreached(reply.Unreachable); line != "guanaco, dev-old (older vesta)" {
		t.Fatalf("line = %q", line)
	}
}
