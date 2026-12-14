package deploy

import "testing"

func TestNotReadyErrorSaysWhyAndWhatToDo(t *testing.T) {
	const log = "/logs/big.log"
	for _, tc := range []struct {
		name string
		st   Status
		want string
	}{
		{"oom", Status{Name: "big", State: Failed, Cause: "oom", Detail: "CUDA error: out of memory", Log: log},
			"big is failed: oom: CUDA error: out of memory (engine log: /logs/big.log); something else holds the card's memory: stop it, then vesta up --force big"},
		{"timeout", Status{Name: "big", State: Failed, Cause: "timeout", Detail: "engine not ready after 15m0s", Log: log},
			"big is failed: timeout: engine not ready after 15m0s (engine log: /logs/big.log); the engine did not report a loaded model in time: read the engine log, and raise timings.ready_timeout in host.json if it only needs longer"},
		{"exit", Status{Name: "big", State: Failed, Cause: "exit:3", Detail: "bad flag", Log: log},
			"big is failed: exit:3: bad flag (engine log: /logs/big.log); the engine exited with code 3: read the engine log, then vesta up big to try again"},
		{"gpu lost", Status{Name: "big", State: Failed, Cause: "gpu-lost", Detail: "GPU is lost"},
			"big is failed: gpu-lost: GPU is lost; the Host needs a reboot"},
		{"gpu unusable", Status{Name: "big", State: Failed, Cause: "gpu-unusable", Detail: "NVML does not start"},
			"big is failed: gpu-unusable: NVML does not start; reboot the Host, or reload the nvidia module"},
		{"claim", Status{Name: "big", State: Drained, Cause: "claim:game", Log: log},
			"big is drained: claim:game (engine log: /logs/big.log); a claim (game) took the cards: vesta up big once it ends"},
		{"stopped by down", Status{Name: "big", State: Stopped, Cause: "cli"},
			"big is stopped: cli; stopped by a down or a free: vesta up big starts it again"},
		{"no known step", Status{Name: "big", State: Failed, Cause: "orphan"}, "big is failed: orphan"},
	} {
		if got := (notReadyError{tc.st}).Error(); got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}
