package app

import (
	"errors"
	"slices"
)

// Isolation is the default (a missing key is on) and model sessions run only there; a background
// supervisor is not offered in any mode. Both refusals happen before native, the gateway or the model
// list exist, so nothing has to be cleaned up.
var (
	ErrModelSessionRequiresIsolation = errors.New("MODEL_SESSION_REQUIRES_ISOLATION: isolation is set to \"off\" in ~/.clauduct/settings.json. Model sessions run only in isolated mode, which keeps native's own background traffic and its stored Claude login on a dedicated configuration folder. Nothing was started. Remove the \"isolation\" key or set it to \"on\" (docs/v2/SETTINGS.md#격리-모드-v0614)")
	ErrBackgroundUnsupported         = errors.New("BACKGROUND_UNSUPPORTED: background sessions, Agent View and native's background supervisor (--bg, --background, agents, attach, respawn, daemon, /background) are not supported in any mode, and no setting turns them on. Nothing was started. Run the session in the foreground; jobs an earlier version started can still be ended with clauduct stop|rm|logs <id>")
)

// backgroundCommands are the first positional tokens that reach native's supervisor.
var backgroundCommands = []string{"agents", "attach", "respawn", "daemon"}

// isolationExempt is the closed list of launches the gate lets through: help and version, native's
// own stop|rm|logs (they start no supervisor and end what an earlier version started), a resident
// regeneration (native is not started again) and the launcher's own --background-stop. Nothing else
// is added to it.
func isolationExempt(args []string, regenerate bool) bool {
	return regenerate || nativeInformation(args) || nativeControl(args) != "" ||
		len(args) == 2 && args[0] == "--background-stop"
}

// backgroundUnsupported reports a launch that asks for native's supervisor: a background option
// anywhere, or one of its subcommands where native dispatches a subcommand from. A prompt that only
// looks like one (-p agents, a value of an option) is not.
func backgroundUnsupported(args []string) bool {
	if BackgroundRequested(args) {
		return true
	}
	positionals, hidden, printed := leadingPositionals(args, 1)
	if printed {
		return false
	}
	if len(positionals) > 0 {
		return slices.Contains(backgroundCommands, positionals[0])
	}
	for j := hidden; hidden >= 0 && j < len(args) && args[j] != "--"; j++ {
		if slices.Contains(backgroundCommands, args[j]) {
			return true
		}
	}
	return false
}

// RequireIsolation is the gate every launch passes before native, the gateway or a resident exists
// (main, StartBackground and Run use it in the same order): a settings file that cannot be read,
// then an explicit "off", then a background request. regenerate is Options.Regenerate != nil.
func RequireIsolation(home string, args []string) error {
	return requireIsolation(home, args, false)
}

func requireIsolation(home string, args []string, regenerate bool) error {
	if isolationExempt(args, regenerate) {
		return nil
	}
	if home == "" {
		return errClauductSettings
	}
	config, err := loadClauductSettings(home)
	if err != nil {
		return err
	}
	if config.Isolation == isolationOff {
		return ErrModelSessionRequiresIsolation
	}
	if backgroundUnsupported(args) {
		return ErrBackgroundUnsupported
	}
	return nil
}
