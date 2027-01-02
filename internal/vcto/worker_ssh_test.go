package vcto

import "testing"

func TestSSHWorkerArgsBatchMode(t *testing.T) {
	w := SSHWorker{Host: "worker-1.example.net", User: "jc", RemoteDir: "/home/jc/p/vala",
		IdentityFile: "/home/jc/.ssh/id_ed25519", KnownHostsFile: "/home/jc/.ssh/known_hosts"}
	args := w.Args()
	want := "ssh -o BatchMode=yes -o StrictHostKeyChecking=yes -o ForwardAgent=no -o ConnectTimeout=10 -o UserKnownHostsFile=/home/jc/.ssh/known_hosts -o GlobalKnownHostsFile=/dev/null -i /home/jc/.ssh/id_ed25519 -o IdentitiesOnly=yes jc@worker-1.example.net"
	if got := join(args); got != want {
		t.Fatalf("%q != %q", got, want)
	}
	if !w.Remote() || (SSHWorker{}).Remote() {
		t.Fatal("Remote must track Host only")
	}
	if got := (SSHWorker{Host: "jc@worker-1"}).Target(); got != "jc@worker-1" {
		t.Fatalf("Target %q", got)
	}
}

func TestSSHWorkerForDecodesLocalUnchanged(t *testing.T) {
	w := WorkerStatus{ID: "local"}
	if SSHWorkerFor(w).Remote() {
		t.Fatal("local worker decoded as remote")
	}
}

func TestShellQuote(t *testing.T) {
	if got := shellQuote("a'b"); got != `'a'\''b'` {
		t.Fatalf("%q", got)
	}
}

func TestProbeRemoteHealthBinaryMap(t *testing.T) {
	if _, ok := remoteBinary("opencode"); !ok {
		t.Fatal("opencode")
	}
	if _, ok := remoteBinary("nope"); ok {
		t.Fatal("nope")
	}
}

func join(a []string) string {
	out := ""
	for _, s := range a {
		if out != "" {
			out += " "
		}
		out += s
	}
	return out
}

func TestSSHWorkerHostTag(t *testing.T) {
	// Remote journal entries carry host=<target>; local ones carry no tag.
	w := SSHWorker{Host: "worker-1"}
	if got := w.Target(); got != "worker-1" {
		t.Fatalf("%q", got)
	}
	if got := w.HostTag(); got != "host=worker-1" {
		t.Fatalf("%q", got)
	}
	if got := (SSHWorker{}).HostTag(); got != "" {
		t.Fatalf("local tag %q", got)
	}
}
