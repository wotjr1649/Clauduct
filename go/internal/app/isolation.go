package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wotjr1649/Clauduct/go/internal/platform"
)

// Isolated mode (#379): Clauduct sessions run native on a dedicated config folder, so the stored
// Claude login and the shared supervisor stay out of reach of the requests native sends on its own.
const (
	isolationOff      = "off"
	isolationOn       = "on"
	pluginCacheDirEnv = "CLAUDE_CODE_PLUGIN_CACHE_DIR"
)

var errIsolationSettings = fmt.Errorf(`%w: isolation must be "off" or "on". Edit ~/.clauduct/settings.json`, errClauductSettings)

// parseIsolation reads the settings value. Anything but the two names is refused, never defaulted.
func parseIsolation(raw json.RawMessage) (string, error) {
	var mode string
	if string(raw) == "null" || json.Unmarshal(raw, &mode) != nil || mode != isolationOff && mode != isolationOn {
		return "", errIsolationSettings
	}
	return mode, nil
}

// Isolated reports whether the settings turn isolated mode on.
func (config ClauductSettings) Isolated() bool { return config.Isolation == isolationOn }

// isolationEnv is what an isolated launch forces in native's OS environment, whatever the launch
// shell says. Routing values (endpoint, token, session) are deliberately not here: the supervisor
// keeps its start environment for every job that follows, so it may only carry what is the same
// for all of them.
func isolationEnv(env map[string]string, dedicated, pluginRoot string) map[string]string {
	forced := map[string]string{
		"CLAUDE_CONFIG_DIR":       dedicated,
		pluginCacheDirEnv:         pluginRoot,
		nonessentialTraffic:       "1", // also what makes native skip its start-up quota check (2.1.321, static)
		"DISABLE_TELEMETRY":       "1",
		"DISABLE_ERROR_REPORTING": "1",
	}
	out := make(map[string]string, len(env)+len(forced))
	for name, value := range env {
		if _, replaced := forced[strings.ToUpper(name)]; !replaced {
			out[name] = value
		}
	}
	for name, value := range forced {
		out[name] = value
	}
	return out
}

func resolveIsolationPluginRoot(env map[string]string, source, cwd string, raw []byte) (string, error) {
	root, _ := windowsEnvValue(env, pluginCacheDirEnv)
	if root == "" {
		values := map[string]string{}
		var settings struct {
			Env map[string]json.RawMessage
		}
		// The same JSON BOM and env shape as deriveSettings.
		if json.Unmarshal(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")), &settings) == nil {
			for name, rawValue := range settings.Env {
				if strings.EqualFold(name, pluginCacheDirEnv) {
					var value string
					if json.Unmarshal(rawValue, &value) == nil {
						values[name] = value
					}
				}
			}
		}
		root, _ = windowsEnvValue(values, pluginCacheDirEnv)
	}
	if root == "" {
		return filepath.Join(source, "plugins"), nil
	}
	return nativePluginRootPath(root, cwd)
}

func nativePluginRootPath(root, cwd string) (string, error) {
	if root == "~" || strings.HasPrefix(root, "~/") || strings.HasPrefix(root, `~\`) {
		home, err := platform.OSUserHome()
		if err != nil {
			return "", errors.New("ISOLATION_PLUGIN_HOME_UNAVAILABLE: the OS home could not be resolved for the plugin cache")
		}
		return filepath.Join(home, strings.TrimLeft(root[1:], `/\`)), nil
	}
	if filepath.IsAbs(root) {
		return filepath.Clean(root), nil
	}
	volume := filepath.VolumeName(root)
	if volume != "" && !strings.EqualFold(volume, filepath.VolumeName(cwd)) {
		return filepath.Abs(root)
	}
	relative := root[len(volume):]
	if relative != "" && os.IsPathSeparator(relative[0]) {
		return filepath.Clean(filepath.VolumeName(cwd) + relative), nil
	}
	return filepath.Join(cwd, relative), nil
}

const isolationMarker = ".clauduct-isolation"

// dedicatedConfigDir is native's configuration folder for isolated sessions. It lives under the
// Clauduct home, outlives every session, and is never created by --help, --version or the
// management commands.
func dedicatedConfigDir(home string) string {
	return filepath.Join(home, ".clauduct", "isolated", "claude")
}

var (
	errIsolationConflict = errors.New("ISOLATION_CONFIG_CONFLICT: CLAUDE_CONFIG_DIR names a folder inside or around Clauduct's isolated configuration folder; nothing was started")
	errIsolationSource   = errors.New("ISOLATION_SOURCE_UNKNOWN: CLAUDE_CONFIG_DIR is Clauduct's isolated folder and its marker does not name your own configuration folder; start clauduct from a shell without CLAUDE_CONFIG_DIR set to it")
	errIsolationChanged  = errors.New("ISOLATION_SOURCE_CHANGED: your configuration folder is not the one the isolated folder was built from; run clauduct --dev --isolation-reset, then start again")
	errIsolationUnsafe   = errors.New("ISOLATION_CONFIG_UNSAFE: the isolated configuration folder or a folder above it is a link or is not a directory; nothing was changed")
	errIsolationMarker   = errors.New("ISOLATION_MARKER_UNREADABLE: the isolated configuration marker is invalid or could not be read; nothing was started. Check its contents and access, or run clauduct --dev --isolation-reset to rebuild the folder")
)

func sameFolder(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

func insideFolder(parent, child string) bool {
	rel, err := filepath.Rel(strings.ToLower(filepath.Clean(parent)), strings.ToLower(filepath.Clean(child)))
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// isolationMarkerFile is what the dedicated folder remembers: when isolated mode first used it,
// and the user's configuration folder it is built from.
type isolationMarkerFile struct {
	Version   int    `json:"version"`
	CreatedAt string `json:"createdAt"`
	Source    string `json:"source"`
	// Custom is whether the source folder came from CLAUDE_CONFIG_DIR: native keeps its global
	// config file inside that folder then, and at ~\.claude.json otherwise.
	Custom bool `json:"custom,omitempty"`
}

func isolationMarkerPresent(dedicated string) bool {
	// A damaged marker still records prior use and cannot clear the cross-mode resume guard.
	_, err := os.Lstat(filepath.Join(dedicated, isolationMarker))
	return !errors.Is(err, os.ErrNotExist)
}

func readIsolationMarker(dedicated string) (isolationMarkerFile, error) {
	path := filepath.Join(dedicated, isolationMarker)
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		raw, err := os.ReadFile(path)
		if err != nil {
			// A concurrent publisher can leave the complete marker briefly unshareable.
			if delay := time.Until(deadline); errors.Is(err, errSharingViolation) && delay > 0 {
				time.Sleep(min(delay, 25*time.Millisecond))
				continue
			}
			return isolationMarkerFile{}, err
		}
		var m isolationMarkerFile
		if len(raw) > 4096 || json.Unmarshal(raw, &m) != nil || m.Version != 1 || !filepath.IsAbs(m.Source) {
			return isolationMarkerFile{}, errIsolationMarker
		}
		return m, nil
	}
}

// isolationSource is the user's configuration folder an isolated launch is built from: what
// CLAUDE_CONFIG_DIR (or ~\.claude) names, unless that is the isolated folder itself -- a clauduct
// started inside an isolated session inherits it -- and then the folder's marker says.
func isolationSource(env map[string]string, cwd, dedicated string) (source string, custom bool, err error) {
	configured := nativeConfigDirectory(env, cwd)
	switch {
	case configured == "":
		return "", false, errIsolationSource
	case sameFolder(configured, dedicated):
		m, err := readIsolationMarker(dedicated)
		if err != nil {
			return "", false, errIsolationSource
		}
		return m.Source, m.Custom, nil
	case insideFolder(dedicated, configured) || insideFolder(configured, dedicated):
		return "", false, errIsolationConflict
	}
	// Refused before anything is made: a junction cannot point at a network share.
	if _, err := junctionTarget(configured); err != nil {
		return "", false, err
	}
	for name, value := range env {
		if strings.EqualFold(name, "CLAUDE_CONFIG_DIR") && value != "" {
			custom = true
		}
	}
	return configured, custom, nil
}

// plainDirectory is a real directory when it exists: not a link, junction or other reparse point.
func plainDirectory(path string) (exists bool, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return true, errIsolationUnsafe
	}
	return true, nil
}

// isolationHosts are the process lookups the supervisor rule needs; a test replaces them.
type isolationHosts struct {
	// lockOwner is the live process a supervisor lock names, or 0 (reports and --isolation-reset).
	lockOwner func(configDir string) int
	// lockState is what a model session start decides on: see supervisorLockState.
	lockState func(configDir string) lockState
}

var osIsolationHosts = isolationHosts{lockOwner: supervisorLockOwner, lockState: supervisorLockState}

// lockState is what the supervisor lock of a configuration folder proves.
type lockState int

const (
	lockNone    lockState = iota // no lock, or its process is gone
	lockLive                     // its process is running: same id and same start time
	lockUnknown                  // anything else: nothing proves the folder has no supervisor
)

type processStatus int

const (
	processGone processStatus = iota
	processRunning
	processUnreadable
)

const supervisorLockBytes = 64 << 10

var (
	errIsolationSupervisorPresent    = errors.New("ISOLATION_SUPERVISOR_PRESENT")
	errIsolationSupervisorUnverified = errors.New("ISOLATION_SUPERVISOR_UNVERIFIED")
)

// isolationSupervisorError refuses a model session start while a native background supervisor lives, or
// may live, on the isolated folder. A session started now could not keep it out of the folder its client
// reads, and nothing here ends a process the user did not ask to end.
type isolationSupervisorError struct {
	kind      error
	dedicated string
	jobs      []string
}

func (e isolationSupervisorError) Is(target error) bool { return target == e.kind }

func (e isolationSupervisorError) Error() string {
	what := "a native background supervisor is running for the isolated folder " + e.dedicated
	if e.kind == errIsolationSupervisorUnverified {
		what = "whether a native background supervisor is running for the isolated folder " + e.dedicated + " could not be verified (its daemon.lock is unreadable, malformed or does not match a process)"
	}
	jobs := ""
	if len(e.jobs) > 0 {
		jobs = " (jobs there: " + strings.Join(e.jobs, ", ") + ")"
	}
	return e.kind.Error() + ": " + what + "; nothing was started. End its jobs first with clauduct stop <id> and clauduct rm <id>" + jobs +
		". When its jobs and attached clients are gone it exits by itself after about 5 seconds. Managing it directly with native (CLAUDE_CONFIG_DIR=" + e.dedicated +
		", claude daemon stop --any) works only after any setting or managed policy that turns Agent View off, and an inherited CLAUDE_CODE_DISABLE_AGENT_VIEW value, are resolved"
}

func supervisorRefusal(dedicated string, host isolationHosts) error {
	var kind error
	switch host.lockState(dedicated) {
	case lockLive:
		kind = errIsolationSupervisorPresent
	case lockUnknown:
		kind = errIsolationSupervisorUnverified
	default:
		return nil
	}
	// Names only, no state is read: the jobs folder may be exactly what is unreadable.
	var jobs []string
	if entries, err := os.ReadDir(filepath.Join(dedicated, "jobs")); err == nil {
		for _, entry := range entries {
			if entry.IsDir() && residentJob.MatchString(entry.Name()) && len(jobs) < 5 {
				jobs = append(jobs, entry.Name())
			}
		}
	}
	return isolationSupervisorError{kind: kind, dedicated: dedicated, jobs: jobs}
}

// supervisorLockState decides from the lock file and the process it names whether a supervisor may be
// running in configDir. Only "none" lets a session start: a lock that cannot be read, is malformed, names
// a process that cannot be inspected, or names one started at another time (a reused id) is unknown.
func supervisorLockState(configDir string) lockState {
	return supervisorLockStateWith(configDir, processStartTime)
}

func supervisorLockStateWith(configDir string, probe func(pid uint32) (uint64, processStatus)) lockState {
	path := filepath.Join(configDir, "daemon.lock")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return lockNone
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > supervisorLockBytes {
		return lockUnknown
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return lockNone
	}
	if err != nil || len(raw) > supervisorLockBytes {
		return lockUnknown
	}
	var lock struct {
		PID         *int64          `json:"pid"`
		ProcStartFt json.RawMessage `json:"procStartFt"`
	}
	if json.Unmarshal(bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf")), &lock) != nil || lock.PID == nil || *lock.PID <= 0 || *lock.PID > 1<<31 {
		return lockUnknown
	}
	var startText string
	// The start time is a decimal string: a JSON number would pass through a float.
	if json.Unmarshal(lock.ProcStartFt, &startText) != nil {
		return lockUnknown
	}
	start, err := strconv.ParseUint(startText, 10, 64)
	if err != nil {
		return lockUnknown
	}
	created, status := probe(uint32(*lock.PID))
	switch {
	case status == processGone:
		return lockNone
	case status == processUnreadable || created != start:
		return lockUnknown
	}
	return lockLive
}

// processStartTime is the creation FILETIME of process pid, from the OS.
func processStartTime(pid uint32) (uint64, processStatus) {
	h, err := syscall.OpenProcess(0x1000, false, pid) // PROCESS_QUERY_LIMITED_INFORMATION
	if err != nil {
		if errors.Is(err, syscall.Errno(87)) /* ERROR_INVALID_PARAMETER */ { // no process has this id
			return 0, processGone
		}
		return 0, processUnreadable
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if syscall.GetExitCodeProcess(h, &code) != nil {
		return 0, processUnreadable
	}
	if code != 259 { // not STILL_ACTIVE: ended, though something still holds a handle
		return 0, processGone
	}
	var created, exited, kernel, user syscall.Filetime
	if syscall.GetProcessTimes(h, &created, &exited, &kernel, &user) != nil {
		return 0, processUnreadable
	}
	return uint64(created.HighDateTime)<<32 | uint64(created.LowDateTime), processRunning
}

// prepareDedicated makes the dedicated folder ready for a native start and returns its marker. It
// never changes a folder that is a link, and it refuses to start while a native supervisor lives or may
// live there (supervisorRefusal), whether or not it predates isolated mode: no background supervisor is
// started by this launcher, so one that exists is not Clauduct's to rely on, and native keeps a
// supervisor's start environment for every session after it.
func prepareDedicated(dedicated, source string, custom bool, now time.Time, host isolationHosts) (isolationMarkerFile, error) {
	// Every folder from the Clauduct home's .clauduct down must be a plain directory when it exists.
	for _, dir := range []string{filepath.Dir(filepath.Dir(dedicated)), filepath.Dir(dedicated), dedicated} {
		if _, err := plainDirectory(dir); err != nil {
			return isolationMarkerFile{}, err
		}
	}
	if err := os.MkdirAll(dedicated, 0o700); err != nil {
		return isolationMarkerFile{}, err
	}
	marker, err := readIsolationMarker(dedicated)
	if errors.Is(err, os.ErrNotExist) {
		if err := supervisorRefusal(dedicated, host); err != nil {
			return isolationMarkerFile{}, err
		}
		marker = isolationMarkerFile{Version: 1, CreatedAt: now.UTC().Format(time.RFC3339Nano), Source: filepath.Clean(source), Custom: custom}
		if err := publishIsolationMarker(dedicated, marker); err == nil {
			return marker, nil
		} else if !errors.Is(err, os.ErrExist) {
			return isolationMarkerFile{}, err
		}
		marker, err = readIsolationMarker(dedicated)
	}
	if err != nil {
		return isolationMarkerFile{}, errIsolationMarker
	}
	if !sameFolder(marker.Source, source) {
		return isolationMarkerFile{}, errIsolationChanged
	}
	if _, err := time.Parse(time.RFC3339Nano, marker.CreatedAt); err != nil {
		return isolationMarkerFile{}, errIsolationMarker
	}
	if err := supervisorRefusal(dedicated, host); err != nil {
		return isolationMarkerFile{}, err
	}
	return marker, nil
}

func publishIsolationMarker(dedicated string, marker isolationMarkerFile) error {
	raw, err := json.Marshal(marker)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dedicated, isolationMarker+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(raw)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	from, err := syscall.UTF16PtrFromString(file.Name())
	if err != nil {
		return err
	}
	to, err := syscall.UTF16PtrFromString(filepath.Join(dedicated, isolationMarker))
	if err != nil {
		return err
	}
	// MoveFile publishes the complete marker without replacing another launch's marker.
	if err := syscall.MoveFile(from, to); err != nil {
		return &os.LinkError{Op: "publish isolation marker", Old: file.Name(), New: filepath.Join(dedicated, isolationMarker), Err: err}
	}
	return nil
}
