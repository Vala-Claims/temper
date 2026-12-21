package connectors

import (
	"errors"
	"os/exec"
	"runtime"
)

// ErrNotConnected reports that no credential is stored. Callers treat it as
// a normal state ("not connected"), never as a failure.
var ErrNotConnected = errors.New("connector: no credential stored")

// CredentialStore persists one connector credential on the platform.
// Implementations must never write the token to a plain file or a log.
type CredentialStore interface {
	// Save replaces any stored credential.
	Save(token SlackToken) error
	// Load returns ErrNotConnected when nothing is stored.
	Load() (SlackToken, error)
	// Delete removes the credential; deleting when absent is a no-op.
	Delete() error
}

// openBrowser launches a URL in the user's default browser. It is a var-
// shaped function so tests can substitute a recorder.
func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
