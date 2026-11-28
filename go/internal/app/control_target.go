package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/wotjr1649/Clauduct/go/internal/wire"
)

// Which configuration folder does `clauduct stop|rm|logs <id>` act on? The current mode's, unless a
// Clauduct record proves the job lives in another one (a job an earlier version dispatched on the
// default folder, or on the isolated one). The choice only reads files, and anything that could change
// the answer but cannot be read or verified refuses the command before native runs: a wrong guess ends
// or deletes another job.
var (
	ErrControlTargetUnverified = errors.New("CONTROL_TARGET_UNVERIFIED")
	ErrControlTargetAmbiguous  = errors.New("CONTROL_TARGET_AMBIGUOUS")
)

type controlTargetError struct {
	kind error
	job  string
}

func (e controlTargetError) Is(target error) bool { return target == e.kind }

func (e controlTargetError) Error() string {
	const direct = " Managing the job directly with native works only after any setting or managed policy that turns Agent View off, and an inherited CLAUDE_CODE_DISABLE_AGENT_VIEW value, are resolved."
	if e.kind == ErrControlTargetAmbiguous {
		return e.kind.Error() + ": job " + e.job + " matches more than one configuration folder, or a Clauduct record names a job that is not the one on disk; nothing was run. Remove the stale record in ~/.clauduct/residents or the job in the folder you do not mean, then run the command again." + direct
	}
	return e.kind.Error() + ": job " + e.job + " could not be tied to one configuration folder, because a Clauduct record or a job state that may belong to it could not be read or verified; nothing was run. Fix or remove the unreadable file under ~/.clauduct/residents or in the job's folder, then run the command again." + direct
}

// controlSelection is a record-proven target. A nil Record means the current mode decides.
type controlSelection struct {
	Config string
	Record *ResidentRecord
}

type stateStatus int

const (
	stateAbsent stateStatus = iota
	statePresent
	stateUnknown
)

// controlOperand is the job id of `stop|rm|logs <id>`: exactly one positional operand shaped as a job id.
func controlOperand(args []string) (string, bool) {
	if len(args) == 2 && residentJob.MatchString(args[1]) {
		return args[1], true
	}
	return "", false
}

// jobStateIsObject is the repository's own object reader (the one nativeJobLink uses) applied to a state document.
func jobStateIsObject(raw []byte) bool {
	_, err := wire.Fields(raw, nil)
	return err == nil
}

// controlJobStateAt reads job's state in config: absent only when the job is provably gone, unknown
// when it could not be read or is not a JSON document.
func controlJobStateAt(config, job string) ([]byte, stateStatus) {
	deadline := time.Now().Add(300 * time.Millisecond)
	for {
		root, err := os.OpenRoot(filepath.Join(config, "jobs"))
		if errors.Is(err, os.ErrNotExist) {
			return nil, stateAbsent
		}
		if err == nil {
			raw, readErr := readNativeJobState(root, filepath.Join(job, "state.json"))
			root.Close()
			switch {
			case readErr == nil && jobStateIsObject(raw):
				return raw, statePresent
			case readErr == nil:
				// Valid JSON that is not an object (null, [], a string) is not a job state either.
				return nil, stateUnknown
			case errors.Is(readErr, os.ErrNotExist) && jobGone(config, job):
				return nil, stateAbsent
			case !errors.Is(readErr, errSharingViolation):
				return nil, stateUnknown
			}
		} else if !errors.Is(err, errSharingViolation) {
			return nil, stateUnknown
		}
		if time.Now().After(deadline) {
			return nil, stateUnknown
		}
		time.Sleep(25 * time.Millisecond)
	}
}

// selectControlTarget chooses the configuration folder for job id. current is the folder the current
// mode would use.
//
//	any record, state or listing that cannot be read or verified     -> CONTROL_TARGET_UNVERIFIED
//	a record whose job identity differs, or two different folders    -> CONTROL_TARGET_AMBIGUOUS
//	exactly one verified folder: it is the current one, or the current one has no such job -> that folder
//	only stale records (their job is provably gone), or none          -> the current mode
func selectControlTarget(home, id, current string) (controlSelection, error) {
	unverified := controlTargetError{ErrControlTargetUnverified, id}
	ambiguous := controlTargetError{ErrControlTargetAmbiguous, id}
	records, ok := listResidentRecords(home)
	if !ok {
		return controlSelection{}, unverified
	}
	var verified []ResidentRecord
	conflict, unknown := false, false
	for _, entry := range records {
		if entry.unknown {
			unknown = true
			continue
		}
		record := entry.record
		if record.Job != id && !slices.Contains(record.Jobs, id) {
			continue
		}
		if record.Config == "" {
			unknown = true
			continue
		}
		config := filepath.Clean(record.Config)
		raw, status := controlJobStateAt(config, id)
		switch status {
		case stateUnknown:
			unknown = true
		case stateAbsent:
			// stale: the job this record names is not there any more
		default:
			var state struct {
				Session string `json:"sessionId"`
			}
			if nativeJobLink(raw) != record.Link || record.Job == id && record.Session != "" && (json.Unmarshal(raw, &state) != nil || state.Session != record.Session) {
				conflict = true
			} else if !slices.ContainsFunc(verified, func(v ResidentRecord) bool { return sameFolder(v.Config, config) }) {
				record.Config = config
				verified = append(verified, record)
			}
		}
	}
	var currentState stateStatus
	if current != "" {
		_, currentState = controlJobStateAt(current, id)
	}
	switch {
	case unknown || currentState == stateUnknown:
		return controlSelection{}, unverified
	case conflict || len(verified) > 1:
		return controlSelection{}, ambiguous
	case len(verified) == 1:
		target := verified[0]
		if !sameFolder(target.Config, current) && currentState == statePresent {
			return controlSelection{}, ambiguous
		}
		return controlSelection{Config: target.Config, Record: &target}, nil
	}
	return controlSelection{}, nil
}

// controlLstat is os.Lstat; a test replaces it to fail one record.
var controlLstat = os.Lstat

type residentEntry struct {
	record  ResidentRecord
	unknown bool
}

// listResidentRecords lists ~/.clauduct/residents without the reclaim sweep collectResidents is. A
// folder that does not exist has no records; one that cannot be listed, or a link, is not known. A
// regular-looking record name (32 hex digits and .json) that cannot be statted, is a link or is not a
// regular file, or cannot be read or understood, is an unknown entry: it may be the record for this job.
// Other names cannot be records and are left alone.
func listResidentRecords(home string) ([]residentEntry, bool) {
	for _, dir := range []string{filepath.Join(home, ".clauduct"), filepath.Join(home, ".clauduct", "residents")} {
		info, err := os.Lstat(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil, true
		}
		if err != nil || !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return nil, false
		}
	}
	dir := filepath.Join(home, ".clauduct", "residents")
	names, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	var out []residentEntry
	for _, name := range names {
		link, isRecord := recordLink(name.Name())
		if !isRecord {
			continue
		}
		path := filepath.Join(dir, name.Name())
		info, err := controlLstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > settingsBytes {
			out = append(out, residentEntry{unknown: true})
			continue
		}
		raw, err := os.ReadFile(path)
		var record ResidentRecord
		if err != nil || len(raw) > settingsBytes || json.Unmarshal(raw, &record) != nil || record.Link != link || record.check() != nil {
			out = append(out, residentEntry{unknown: true})
			continue
		}
		out = append(out, residentEntry{record: record})
	}
	return out, true
}

func recordLink(name string) (string, bool) {
	link, found := strings.CutSuffix(name, ".json")
	return link, found && residentLink.MatchString(link)
}
