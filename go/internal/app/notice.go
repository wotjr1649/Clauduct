package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// noticeOnce says text on w the first time name is seen under ~/.clauduct/notices and stays quiet
// after. A marker that cannot be made is not a reason to hide what the user needs to know: the
// notice is then said every time.
func noticeOnce(home, name string, w io.Writer, text string) {
	if w == nil {
		return
	}
	dir := filepath.Join(home, ".clauduct", "notices")
	if os.MkdirAll(dir, 0o700) == nil {
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			file.Close()
		} else if errors.Is(err, os.ErrExist) {
			return
		}
	}
	fmt.Fprintln(w, text)
}

// isolationDefaultNotice is what the first isolated launch of an upgraded installation says: the
// default changed under the user, and a few folders were made in their own configuration folder.
func isolationDefaultNotice(source string) string {
	return "clauduct: isolation is now the default. Your sessions, prompt history and shared assets (rules, agents, skills, plugins, projects ...) are shared with your configuration folder " + source +
		" through links, and empty shared folders are created there when missing. Your stored Claude login is not copied, native's automatic updates and other non-essential traffic are off, and background sessions are not supported. Details: docs/v2/SETTINGS.md#격리-모드-v0614"
}
