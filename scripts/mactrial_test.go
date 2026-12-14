package scripts

// The tests of scripts/mactrial.sh, the borrowed-MacBook trial. They run the real script on any machine with bash, with
// fakes in place of the macOS tools and of vesta (testdata/mactrial/shims): what they prove is the script's own logic,
// that is what it refuses, what it writes, how it sanitizes, what each step concludes from what it sees, and that
// teardown revokes everything it made. That the real tools print what the shims print is the owner's first run.

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
)

// rig is one test's machine: a home directory, the shims on the PATH, the fakes' state.
type rig struct {
	t                        *testing.T
	root, home, trial, shims string
	fake, cookbook, script   string
	raw                      string
	extraEnv                 []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("no jq")
	}
	// A short root, not t.TempDir() or $TMPDIR (a Mac's is /private/var/folders/...): the control socket path of the trial
	// folder must stay under 104 bytes.
	root, err := os.MkdirTemp("/tmp", "mt")
	if err != nil {
		t.Fatal(err)
	}
	root, _ = filepath.EvalSymlinks(root)
	t.Cleanup(func() {
		_ = exec.Command("pkill", "-KILL", "-f", root).Run()
		os.RemoveAll(root)
	})
	r := &rig{t: t, root: root, home: filepath.Join(root, "home")}
	r.trial = filepath.Join(r.home, "vesta-trial")
	r.fake = filepath.Join(root, "fake")
	r.cookbook = filepath.Join(root, "cookbook")
	r.shims = filepath.Join(root, "shims")
	r.script, _ = filepath.Abs("mactrial.sh")
	r.raw, _ = filepath.Abs("testdata/mactrial/raw")
	for _, d := range []string{r.home, r.cookbook, r.fake} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyDir(t, "testdata/mactrial/shims", r.shims)
	return r
}

func copyDir(t *testing.T, from, to string) {
	t.Helper()
	if err := os.MkdirAll(to, 0o755); err != nil {
		t.Fatal(err)
	}
	ents, err := os.ReadDir(from)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(from, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(to, e.Name()), b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func (r *rig) env() []string {
	return append([]string{
		"PATH=" + r.shims + ":/usr/bin:/bin",
		"HOME=" + r.home,
		"VESTA_TRIAL_DIR=" + r.trial,
		"MACTRIAL_ANY_OS=1",
		"MACTRIAL_STAMP=" + filepath.Join(r.root, "stamp"),
		"MACTRIAL_TICK=0.05",
		"SERVE_STOP_WAIT=100",
		"MT_ROOT=" + r.root,
		"MT_RAW=" + r.raw,
		"MT_FAKE=" + r.fake,
		"TMPDIR=" + r.root,
		"LC_ALL=C",
	}, r.extraEnv...)
}

// run runs the script and returns its combined output and exit code.
func (r *rig) run(args ...string) (string, int) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bashPath(), append([]string{r.script}, args...)...)
	cmd.Env = r.env()
	cmd.Dir = r.root
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			r.t.Fatalf("running the script: %v", err)
		}
		code = ee.ExitCode()
	}
	return out.String(), code
}

// ok runs the script and fails the test unless it exits 0.
func (r *rig) ok(args ...string) string {
	r.t.Helper()
	out, code := r.run(args...)
	if code != 0 {
		r.t.Fatalf("mactrial.sh %s exited %d:\n%s", strings.Join(args, " "), code, out)
	}
	return out
}

func (r *rig) token() string {
	r.t.Helper()
	out := r.ok("checklist")
	m := regexp.MustCompile(`token: (\d+)`).FindStringSubmatch(out)
	if m == nil {
		r.t.Fatalf("no token in the checklist output:\n%s", out)
	}
	return m[1]
}

func (r *rig) setup(extra ...string) (string, int) {
	r.t.Helper()
	args := append([]string{
		"setup", "--ack-checklist", r.token(),
		"--vesta", filepath.Join(r.shims, "vesta"), "--cookbook", r.cookbook,
		"--model", "qwen-small", "--big-model", "big-model",
	}, extra...)
	return r.run(args...)
}

func (r *rig) mustSetup(extra ...string) {
	r.t.Helper()
	if out, code := r.setup(extra...); code != 0 {
		r.t.Fatalf("setup exited %d:\n%s", code, out)
	}
}

func (r *rig) read(rel string) string {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(r.trial, rel))
	if err != nil {
		r.t.Fatal(err)
	}
	return string(b)
}

func (r *rig) exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (r *rig) verdicts() string {
	r.t.Helper()
	return r.read("results/verdicts.txt")
}

func mustContain(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s does not contain %q:\n%s", what, w, text)
		}
	}
}

func noFail(t *testing.T, verdicts string) {
	t.Helper()
	for _, l := range strings.Split(verdicts, "\n") {
		if strings.HasPrefix(l, "FAIL") {
			t.Errorf("verdict: %s", l)
		}
	}
}

func TestRefusesWithoutTheUninstallChecklist(t *testing.T) {
	r := newRig(t)
	vesta := filepath.Join(r.shims, "vesta")
	base := []string{"setup", "--vesta", vesta, "--cookbook", r.cookbook, "--model", "m"}

	out, code := r.run(base...)
	if code == 0 || !strings.Contains(out, "checklist") {
		t.Fatalf("setup without --ack-checklist: exit %d\n%s", code, out)
	}
	out, code = r.run(append(base, "--ack-checklist", "12345")...)
	if code == 0 || !strings.Contains(out, "not this checklist's token") {
		t.Fatalf("setup with a wrong token: exit %d\n%s", code, out)
	}
	if r.exists(r.trial) || r.exists(filepath.Join(r.root, "stamp")) {
		t.Fatal("a refused setup left the folder or the stamp behind")
	}
	if out, code = r.run("step", "1"); code == 0 || !strings.Contains(out, "run setup first") {
		t.Fatalf("step 1 without a folder: exit %d\n%s", code, out)
	}

	r.mustSetup()
	// A folder without the checklist, or with another one, is refused by every command.
	path := filepath.Join(r.trial, "UNINSTALL.txt")
	if err := os.WriteFile(path, []byte("a shorter list\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"step", "1"}, {"status"}, {"teardown", "--discard-results"}, {"env"}} {
		out, code := r.run(args...)
		if code == 0 || !strings.Contains(out, "not this script's checklist") {
			t.Errorf("%v with another checklist: exit %d\n%s", args, code, out)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if out, code = r.run("step", "1"); code == 0 || !strings.Contains(out, "refusing to run without the uninstall checklist") {
		t.Fatalf("step 1 without UNINSTALL.txt: exit %d\n%s", code, out)
	}
}

func TestSetupMakesTheFolderAndAHostJSONVestaLoads(t *testing.T) {
	r := newRig(t)
	r.mustSetup("--macmon", filepath.Join(r.shims, "macmon"), "--macmon-sha256", fileSHA(t, filepath.Join(r.shims, "macmon")))

	for _, p := range []string{"bin/vesta", "bin/macmon", "cookbook", "UNINSTALL.txt", "ledger", "state/vesta", "config/vesta/host.json"} {
		if !r.exists(filepath.Join(r.trial, p)) {
			t.Errorf("setup did not make %s", p)
		}
	}
	if !r.exists(filepath.Join(r.root, "stamp")) {
		t.Error("setup did not touch the stamp")
	}
	if fi, _ := os.Stat(r.trial); fi.Mode().Perm() != 0o700 {
		t.Errorf("the folder is %v, want 0700", fi.Mode().Perm())
	}
	// The host.json is read by vesta's own loader, which refuses unknown keys.
	h, err := config.Load(filepath.Join(r.trial, "config/vesta/host.json"))
	if err != nil {
		t.Fatalf("vesta cannot load the host.json setup wrote: %v\n%s", err, r.read("config/vesta/host.json"))
	}
	if h.Name != "trial-mac" || len(h.Cards) != 1 || h.Cards[0] != "apple-m2-16gb" ||
		len(h.Listen) != 1 || h.Listen[0] != "127.0.0.1:7700" || h.Cookbook != filepath.Join(r.trial, "cookbook") {
		t.Errorf("host.json = %+v", h)
	}
	mustContain(t, "UNINSTALL.txt", r.read("UNINSTALL.txt"), "bootout", "tailscale logout", "authorized_keys", "vesta host rm", "leftovers")

	out, code := r.setup()
	if code == 0 || !strings.Contains(out, "exists already") {
		t.Errorf("a second setup: exit %d\n%s", code, out)
	}
}

func TestSetupRefusesWhatWouldCollideOrFail(t *testing.T) {
	cases := []struct {
		name string
		prep func(t *testing.T, r *rig) []string
		want string
	}{
		{"a getvesta LaunchAgent", func(t *testing.T, r *rig) []string {
			dir := filepath.Join(r.home, "Library", "LaunchAgents")
			_ = os.MkdirAll(dir, 0o755)
			_ = os.WriteFile(filepath.Join(dir, "app.getvesta.vesta.plist"), []byte("<plist/>"), 0o644)
			return nil
		}, "already runs Vesta"},
		{"a listener on 7700", func(t *testing.T, r *rig) []string {
			_ = os.WriteFile(filepath.Join(r.fake, "foreign-listener"), []byte("COMMAND PID\nnode 1 u 3u IPv4 TCP *:7700 (LISTEN)\n"), 0o644)
			return nil
		}, "listens on port 7700"},
		{"a control socket path over 103 bytes", func(t *testing.T, r *rig) []string {
			r.extraEnv = append(r.extraEnv, "VESTA_TRIAL_DIR="+filepath.Join(r.home, strings.Repeat("deep", 20)))
			return nil
		}, "104 is the limit"},
		{"a folder with an odd character", func(t *testing.T, r *rig) []string {
			r.extraEnv = append(r.extraEnv, "VESTA_TRIAL_DIR="+filepath.Join(r.home, "a b"))
			return nil
		}, "may hold only"},
		{"a wrong vesta checksum", func(t *testing.T, r *rig) []string {
			return []string{"--vesta-sha256", strings.Repeat("0", 64)}
		}, "sha256"},
		{"macmon without a checksum", func(t *testing.T, r *rig) []string {
			return []string{"--macmon", filepath.Join(r.shims, "macmon")}
		}, "--macmon needs --macmon-sha256"},
		{"a macmon that is not the pinned one", func(t *testing.T, r *rig) []string {
			return []string{"--macmon", filepath.Join(r.shims, "macmon"), "--macmon-sha256", strings.Repeat("0", 64)}
		}, "macmon's sha256"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t)
			extra := c.prep(t, r)
			out, code := r.setup(extra...)
			if code == 0 || !strings.Contains(out, c.want) {
				t.Fatalf("setup: exit %d, want a refusal naming %q:\n%s", code, c.want, out)
			}
			if dir := trialDirOf(r); r.exists(dir) {
				t.Errorf("a refused setup left %s behind", dir)
			}
		})
	}
}

func trialDirOf(r *rig) string {
	dir := r.trial
	for _, e := range r.extraEnv {
		if v, ok := strings.CutPrefix(e, "VESTA_TRIAL_DIR="); ok {
			dir = v
		}
	}
	return dir
}

func fileSHA(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("sha256sum", path).Output()
	if err != nil {
		out, err = exec.Command("shasum", "-a", "256", path).Output()
	}
	if err != nil {
		t.Skip("no sha256sum or shasum")
	}
	return strings.Fields(string(out))[0]
}

// The identifying strings of testdata/mactrial/raw and of the fake user and host.
var secrets = []string{
	"C02FAKE0SER1", "11111111-2222-3333-4444-555555555555", "00008112-0001AAAA0000BBBB",
	"janedoe", "janes-macbook-air", "aabbccddeeff",
}

func TestStep1KeepsOnlySanitizedFixtures(t *testing.T) {
	r := newRig(t)
	r.mustSetup()
	r.ok("step", "1")

	golden, err := filepath.Glob("testdata/mactrial/golden/*.txt")
	if err != nil || len(golden) == 0 {
		t.Fatalf("no golden files: %v", err)
	}
	for _, g := range golden {
		want, _ := os.ReadFile(g)
		got := r.read("fixtures/" + filepath.Base(g))
		if got != string(want) {
			t.Errorf("fixtures/%s differs from %s:\n%s", filepath.Base(g), g, got)
		}
	}
	ents, _ := os.ReadDir(filepath.Join(r.trial, "fixtures"))
	if len(ents) != len(golden) {
		t.Errorf("%d fixtures, %d golden files", len(ents), len(golden))
	}
	// Nothing identifying anywhere in the folder, raw captures included, once step 1 is over.
	err = filepath.Walk(r.trial, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || strings.HasSuffix(p, "/ledger") {
			return err
		}
		b, _ := os.ReadFile(p)
		for _, s := range secrets {
			if bytes.Contains(b, []byte(s)) && !strings.Contains(p, "/bin/") {
				t.Errorf("%s still holds %q", p, s)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.exists(filepath.Join(r.trial, "tmp", "raw")) {
		t.Error("the raw captures are still in tmp/raw")
	}
}

func TestProtocolStepsOneToSevenThenTeardownLeavesNothing(t *testing.T) {
	r := newRig(t)
	r.mustSetup("--macmon", filepath.Join(r.shims, "macmon"), "--macmon-sha256", fileSHA(t, filepath.Join(r.shims, "macmon")))
	for _, n := range []string{"1", "2", "3", "4", "5", "6", "7"} {
		out := r.ok("step", n)
		noFail(t, r.verdicts())
		if t.Failed() {
			t.Fatalf("step %s:\n%s", n, out)
		}
	}
	v := r.verdicts()
	t.Logf("verdicts:\n%s", v)
	mustContain(t, "verdicts", v,
		"PASS  host check reports no error",
		"PASS  port 7700 listens on loopback only",
		"PASS  request 3 answered 200",
		"within 1 % of llama.cpp's recommendedMaxWorkingSetSize",
		"is within 10 % of ioreg",
		"is within 15 % of llama.cpp's Metal buffers",
		"PASS  util rose above 0 during decode",
		"PASS  fit qwen-small says yes",
		"PASS  fit big-model says no",
		"PASS  the no names the limit and the reserve",
		"serve killed with -9: the engine was gone after",
		"engine killed with -9: the Deployment is failed (cause: the engine exited: killed)",
		"PASS  SIGINT on serve: serve and the engine stopped",
		"PASS  no orphan in pgrep 'llama|vesta'",
		"PASS  the LaunchAgent serves",
		"PASS  the engine is gone after the agent was kicked",
		"PASS  the start stopped the dummy agent and it stayed stopped",
	)
	// The LaunchAgent ran the trial's own vesta in the trial's own folders: its log is in the folder.
	if !strings.Contains(r.read("state/vesta/serve.log"), "vesta serve: up") {
		t.Errorf("serve.log of the trial folder:\n%s", r.read("state/vesta/serve.log"))
	}
	mustContain(t, "host.json", r.read("config/vesta/host.json"), `"yield": ["app.getvesta.trial.dummy"]`)
	plists := filepath.Join(r.home, "Library", "LaunchAgents")
	for _, p := range []string{"app.getvesta.vesta.plist", "app.getvesta.trial.dummy.plist"} {
		if !r.exists(filepath.Join(plists, p)) {
			t.Errorf("step 7 did not install %s", p)
		}
	}

	// Before teardown, step 10 reports what is left.
	if out, code := r.run("leftovers", "--keep-stamp"); code == 0 || !strings.Contains(out, "FAIL") {
		t.Errorf("leftovers while the trial is installed: exit %d\n%s", code, out)
	}
	out := r.ok("teardown", "--discard-results")
	mustContain(t, "teardown", out, "LaunchAgents booted out", "serve and the engines stopped")
	if r.exists(r.trial) {
		t.Error("teardown left the trial folder")
	}
	for _, p := range []string{"app.getvesta.vesta.plist", "app.getvesta.trial.dummy.plist"} {
		if r.exists(filepath.Join(plists, p)) {
			t.Errorf("teardown left %s", p)
		}
	}
	if left := r.procs(); left != "" {
		t.Errorf("processes left after teardown:\n%s", left)
	}
	out = r.ok("leftovers")
	mustContain(t, "leftovers", out, "PASS  no getvesta LaunchAgent plist", "PASS  nothing uses port 7700", "PASS  no vesta, llama or macmon process", "step 10 done")
	if r.exists(filepath.Join(r.root, "stamp")) {
		t.Error("a green step 10 keeps the stamp")
	}
}

// procs lists what the test's fakes still run.
func (r *rig) procs() string {
	out, _ := exec.Command("sh", "-c", "ps -axo pid=,command= | grep -F "+r.root+" | grep -v -e grep -e 'ps -axo' || true").Output()
	return strings.TrimSpace(string(out))
}

func TestStep6FailsWhenAnEngineOutlivesServe(t *testing.T) {
	r := newRig(t)
	r.mustSetup()
	r.extraEnv = append(r.extraEnv, "MT_NO_GUARD=1")
	r.ok("step", "3")
	r.ok("step", "4")
	out, code := r.run("step", "6")
	if code == 0 {
		t.Fatalf("step 6 passed with an engine that survives kill -9 of serve:\n%s", out)
	}
	mustContain(t, "step 6", out, "FAIL  serve killed with -9: the engine is still running after 10 s")
}

func TestStep4FailsWhenTheLimitIsNotWhatLlamaCppLogged(t *testing.T) {
	r := newRig(t)
	r.mustSetup()
	r.extraEnv = append(r.extraEnv, "MT_LIMIT=21474836480")
	r.ok("step", "3")
	out, code := r.run("step", "4")
	if code == 0 {
		t.Fatalf("step 4 passed with a limit twice what llama.cpp logged:\n%s", out)
	}
	mustContain(t, "step 4", out, "FAIL  Vesta's limit 21474836480 differs", "the rule is replaced (decision 7)")
}

func TestStep3FailsWhenServeListensBeyondLoopback(t *testing.T) {
	r := newRig(t)
	r.mustSetup()
	hj := filepath.Join(r.trial, "config/vesta/host.json")
	b, _ := os.ReadFile(hj)
	if err := os.WriteFile(hj, bytes.ReplaceAll(b, []byte(`"127.0.0.1:7700"`), []byte(`"127.0.0.1:7700", "100.64.0.9:7700"`)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, code := r.run("step", "3")
	if code == 0 || !strings.Contains(out, "FAIL  port 7700 listens beyond loopback") {
		t.Fatalf("step 3: exit %d\n%s", code, out)
	}
}

func TestJoinMakesRevocableKeysAndTeardownRevokesThem(t *testing.T) {
	r := newRig(t)
	r.mustSetup()
	join := []string{"step", "8", "--home", "home.example", "--home-name", "home", "--alias", "qwen-small"}

	// First run: the key for the trial is made, and nothing else happens until the owner has authorised it.
	out, code := r.run(join...)
	if code != 4 {
		t.Fatalf("first step 8: exit %d, want 4\n%s", code, out)
	}
	mustContain(t, "first step 8", out, "restrict ssh-ed25519 ", "vesta-trial-")
	if !r.exists(filepath.Join(r.trial, "ssh", "id_ed25519")) {
		t.Fatal("no ssh key in the trial folder")
	}
	if strings.Contains(r.read("ssh/config"), ".ssh/id_") {
		t.Error("the trial's ssh config reaches for the user's own keys")
	}
	ledger := r.read("ledger")
	mustContain(t, "ledger", ledger, "ssh-key\t", "home-ssh-key\t")

	// The owner adds the line on the home Host; the Tailscale key comes from the environment and goes to no file.
	if err := os.MkdirAll(filepath.Join(r.fake, "home"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.fake, "home", "authorized"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	const authKey = "tskey-auth-kTESTSECRET123-abcdefghij"
	r.extraEnv = append(r.extraEnv, "MACTRIAL_TS_AUTHKEY="+authKey)
	out = r.ok(join...)
	noFail(t, r.verdicts())
	mustContain(t, "step 8", out, "joined the tailnet", "vesta host add home.example", "answered 200")
	h, err := config.Load(filepath.Join(r.trial, "config/vesta/host.json"))
	if err != nil || len(h.Listen) != 2 || h.Listen[1] != "100.64.1.2:7700" {
		t.Errorf("host.json listen after the join = %v (%v)", h.Listen, err)
	}
	if got := readFile(t, filepath.Join(r.fake, "peer.add")); strings.TrimSpace(got) != "home.example" {
		t.Errorf("host add was run for %q", got)
	}
	if got := readFile(t, filepath.Join(r.fake, "ts", "key-seen-by-up")); got != authKey {
		t.Errorf("tailscale up read the key file %q, want the auth key", got)
	}
	// The key is on no command line, in no file left behind, and in no log.
	_ = filepath.Walk(r.root, func(p string, fi os.FileInfo, err error) error {
		if err != nil || fi.IsDir() || strings.HasSuffix(p, "key-seen-by-up") {
			return nil
		}
		if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("kTESTSECRET123")) {
			t.Errorf("%s holds the Tailscale auth key", p)
		}
		return nil
	})
	if r.exists(filepath.Join(r.trial, "secrets", "tskey")) {
		t.Error("the auth key file was kept")
	}

	// Teardown revokes the ssh key and the peer keys by itself, logs out of Tailscale, and then waits for the one
	// thing only the admin console can do.
	out, code = r.run("teardown", "--discard-results")
	if code != 3 {
		t.Fatalf("teardown with the admin console not confirmed: exit %d, want 3\n%s", code, out)
	}
	mustContain(t, "teardown", out, "OPEN  delete the node vesta-trial-", "--confirm tailscale-admin", "no longer logs in to home.example")
	if r.exists(filepath.Join(r.fake, "home", "authorized")) {
		t.Error("the trial key is still authorised on the home Host")
	}
	if got := readFile(t, filepath.Join(r.fake, "peer.rm")); strings.TrimSpace(got) != "home" {
		t.Errorf("host rm was run for %q, want home", got)
	}
	if r.exists(filepath.Join(r.fake, "ts", "loggedin")) {
		t.Error("tailscale is still logged in")
	}
	if !r.exists(r.trial) {
		t.Fatal("teardown deleted the folder with the admin console step still open")
	}
	out = r.ok("teardown", "--discard-results", "--confirm", "tailscale-admin")
	if r.exists(r.trial) {
		t.Errorf("the second teardown left the folder:\n%s", out)
	}
}

func TestTeardownProvesRevocationOrStaysOpen(t *testing.T) {
	r := newRig(t)
	r.mustSetup()
	join := []string{"step", "8", "--home", "home.example", "--home-name", "home", "--alias", "qwen-small"}
	if _, code := r.run(join...); code != 4 {
		t.Fatalf("first step 8: exit %d", code)
	}
	// The home Host is unreachable: no proof of revocation, so teardown does not finish and does not delete the ledger.
	if err := os.WriteFile(filepath.Join(r.shims, "ssh"), []byte("#!/bin/sh\necho 'ssh: connect to host home.example port 22: Operation timed out' >&2\nexit 255\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, code := r.run("teardown", "--discard-results")
	if code != 3 || !strings.Contains(out, "could not prove the trial key is revoked on home.example (unreachable)") {
		t.Fatalf("teardown with the home Host unreachable: exit %d\n%s", code, out)
	}
	if !r.exists(r.trial) {
		t.Fatal("the folder is gone")
	}
	out = r.ok("teardown", "--discard-results", "--confirm", "home-ssh-key")
	if r.exists(r.trial) {
		t.Errorf("--confirm home-ssh-key did not let teardown finish:\n%s", out)
	}
}

func TestTeardownWillNotDiscardTheFixturesUnasked(t *testing.T) {
	r := newRig(t)
	r.mustSetup()
	r.ok("step", "1")
	out, code := r.run("teardown")
	if code == 0 || !strings.Contains(out, "--keep-results DIR") {
		t.Fatalf("teardown with fixtures and no flag: exit %d\n%s", code, out)
	}
	if !r.exists(r.trial) {
		t.Fatal("the folder was deleted")
	}
	keep := filepath.Join(r.root, "kept")
	r.ok("teardown", "--keep-results", keep)
	if r.exists(r.trial) {
		t.Error("teardown left the folder")
	}
	want, _ := os.ReadFile("testdata/mactrial/golden/system_profiler_hardware.txt")
	got, err := os.ReadFile(filepath.Join(keep, "fixtures", "system_profiler_hardware.txt"))
	if err != nil || string(got) != string(want) {
		t.Errorf("kept fixture: %v\n%s", err, got)
	}
}

func TestRenderedPlistsRunTheTrialsOwnVestaInTheTrialFolder(t *testing.T) {
	r := newRig(t)
	r.mustSetup()
	agent := r.ok("render-plist", "agent")
	mustContain(t, "agent plist", agent,
		"<string>app.getvesta.vesta</string>",
		"<string>"+r.trial+"/bin/vesta</string>",
		"<key>XDG_CONFIG_HOME</key>\n\t\t<string>"+r.trial+"/config</string>",
		"<key>XDG_STATE_HOME</key>\n\t\t<string>"+r.trial+"/state</string>",
		"<key>XDG_DATA_HOME</key>\n\t\t<string>"+r.trial+"/data</string>",
		"<key>XDG_CACHE_HOME</key>\n\t\t<string>"+r.trial+"/cache</string>",
		"<string>"+r.trial+"/state/vesta/serve.log</string>",
		"<string>"+r.trial+"/bin:/opt/homebrew/bin:",
		"<key>ExitTimeOut</key>", "<key>KeepAlive</key>",
	)
	if strings.Contains(agent, "@HOME@") || strings.Contains(agent, r.home+"/.local") {
		t.Errorf("the agent plist still points outside the trial folder:\n%s", agent)
	}
	dummy := r.ok("render-plist", "dummy")
	mustContain(t, "dummy plist", dummy, "<string>app.getvesta.trial.dummy</string>", "<string>/bin/sleep</string>")
	if strings.Contains(dummy, "KeepAlive") {
		t.Error("the dummy agent has KeepAlive: Vesta would be restarted against by launchd")
	}
	for name, text := range map[string]string{"agent": agent, "dummy": dummy} {
		d := xml.NewDecoder(strings.NewReader(text))
		d.Strict = false
		for {
			if _, err := d.Token(); err != nil {
				if err != io.EOF {
					t.Errorf("the %s plist is not well-formed: %v", name, err)
				}
				break
			}
		}
	}
}

func TestScriptIsValidBashAndShellcheckClean(t *testing.T) {
	files := []string{"mactrial.sh"}
	shims, _ := filepath.Glob("testdata/mactrial/shims/*")
	files = append(files, shims...)
	for _, f := range files {
		if out, err := exec.Command("bash", "-n", f).CombinedOutput(); err != nil {
			t.Errorf("bash -n %s: %v\n%s", f, err, out)
		}
	}
	sc, err := exec.LookPath("shellcheck")
	if err != nil {
		if os.Getenv("CI") != "" && runtime.GOOS == "linux" {
			t.Fatal("no shellcheck on the PATH of the CI runner")
		}
		t.Skip("no shellcheck on the PATH (CI runs it on Linux)")
	}
	if out, err := exec.Command(sc, append([]string{"-x"}, files...)...).CombinedOutput(); err != nil {
		t.Errorf("shellcheck:\n%s", out)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// bashPath is the bash the script runs under: on a Mac the one the owner's Mac has, which is 3.2.
func bashPath() string {
	if runtime.GOOS == "darwin" {
		return "/bin/bash"
	}
	return "bash"
}
