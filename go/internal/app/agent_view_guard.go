package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// errAgentViewSettings refuses a launch whose user, project or local settings do not keep native's
// Agent View off. The OS environment of every model session carries CLAUDE_CODE_DISABLE_AGENT_VIEW=1,
// but native lets a settings env value of its own undo that for the client (measured 2.1.332: "0"
// turns it back on, in any letter case and with a BOM), and a supervisor it could then reach would
// outlive the session. Only the string "1" is accepted: "true" and 1 were not measured to turn it on,
// and the contract stays one value. Names and scopes are printed, never values.
var errAgentViewSettings = errors.New("AGENT_VIEW_SETTINGS_REFUSED: a settings file sets CLAUDE_CODE_DISABLE_AGENT_VIEW to something other than the string \"1\" or could not be verified; this launcher does not support background sessions or Agent View, so nothing was started. Remove that env entry or set it to \"1\"")

func agentViewSettingsError(scope string) error {
	return fmt.Errorf("%w (%s)", errAgentViewSettings, scope)
}

// scanAgentViewSettings reads the settings files native loads for this launch -- the user's own
// configuration folder (source: what the isolated folder was built from, not the folder native is
// started on), then the project and local files of the working directory only -- and refuses the
// launch before the model list or the gateway when any of them could turn Agent View on. A source
// --setting-sources leaves out is neither read nor refused; a missing file is fine.
func scanAgentViewSettings(args []string, cwd, source string) error {
	var cli cliRoles
	if err := cli.scope(args, cwd); err != nil {
		return agentViewSettingsError("arguments")
	}
	for _, file := range []struct{ scope, path string }{
		{"user", filepath.Join(source, "settings.json")},
		{"project", filepath.Join(cwd, ".claude", "settings.json")},
		{"local", filepath.Join(cwd, ".claude", "settings.local.json")},
	} {
		if !cli.source(file.scope) {
			continue
		}
		raw, err := boundedRoleFile(file.path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !agentViewKeptOff(raw) {
			return agentViewSettingsError(file.scope)
		}
	}
	return nil
}

// agentViewKeptOff reports whether a settings document leaves Agent View off: an object whose env, if
// any, is an object in which every spelling of the name (native reads them case-insensitively) is
// "1". Anything else that is not provably that -- not JSON, not an object, env not an object -- is not.
func agentViewKeptOff(raw []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))))
	open, err := dec.Token()
	if delim, ok := open.(json.Delim); err != nil || !ok || delim != '{' {
		return false
	}
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return false
		}
		if name != "env" {
			continue
		}
		if !envKeepsAgentViewOff(value) {
			return false
		}
	}
	if _, err = dec.Token(); err != nil { // the closing brace
		return false
	}
	// Nothing may follow the one object: trailing bytes or a second value make the file something else than a settings object.
	_, err = dec.Token()
	return errors.Is(err, io.EOF)
}

func envKeepsAgentViewOff(raw json.RawMessage) bool {
	dec := json.NewDecoder(bytes.NewReader(raw))
	open, err := dec.Token()
	if delim, ok := open.(json.Delim); err != nil || !ok || delim != '{' {
		return false
	}
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok {
			return false
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return false
		}
		if !strings.EqualFold(name, agentViewOff) {
			continue
		}
		var text string
		if json.Unmarshal(value, &text) != nil || text != "1" {
			return false
		}
	}
	_, err = dec.Token()
	return err == nil
}
