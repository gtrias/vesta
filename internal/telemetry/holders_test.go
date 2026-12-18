package telemetry

import "testing"

const smiTable = `Thu Dec 18 10:00:00 2026
+-----------------------------------------------------------------------------------------+
| NVIDIA-SMI 580.95.05              Driver Version: 580.95.05      CUDA Version: 13.0     |
|=========================================+========================+======================|
|   0  NVIDIA GeForce RTX 5090        Off |   00000000:01:00.0  On |                  N/A |
| 30%   45C    P2             95W /  575W |   17000MiB /  32607MiB |     12%      Default |
+-----------------------------------------------------------------------------------------+

+-----------------------------------------------------------------------------------------+
| Processes:                                                                              |
|  GPU   GI   CI              PID   Type   Process name                        GPU Memory |
|        ID   ID                                                                Usage      |
|=========================================================================================|
|    0   N/A  N/A            2214      G   /usr/bin/gnome-shell                    16584MiB |
|    0   N/A  N/A            4310      G   ...irefox/firefox --type=renderer          256MiB |
|    0   N/A  N/A            9001    C+G   /usr/bin/llama-server                    8192MiB |
|    1   N/A  N/A            4310      G   /usr/lib/firefox/firefox                    64MiB |
+-----------------------------------------------------------------------------------------+
`

func TestParseHoldersReadsTheProcessTableLargestFirst(t *testing.T) {
	got := ParseHolders(smiTable)
	if len(got) != 3 {
		t.Fatalf("%d holders %+v, want 3", len(got), got)
	}
	want := []Holder{{2214, "gnome-shell", 16584 << 20}, {9001, "llama-server", 8192 << 20}, {4310, "firefox", 320 << 20}}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("holder %d = %+v, want %+v", i, got[i], w)
		}
	}
}

func TestParseHoldersWithNoProcesses(t *testing.T) {
	out := "| Processes:\n|  No running processes found                                                             |\n"
	if got := ParseHolders(out); len(got) != 0 {
		t.Fatalf("holders %+v, want none", got)
	}
}
