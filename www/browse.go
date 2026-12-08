package www

import (
	"log"
	"os/exec"
	"runtime"
)

// Browse opens the specified URL in the default browser
func Browse(url string, browser string) error {
	var cmd string
	var args []string

	switch runtime.GOOS {
	case "windows":
		cmd = "cmd"
		args = []string{"/c", "start", browser}
	case "darwin":
		cmd = "open"
		if browser != "" {
			args = []string{"-a", browser}
		}
	default: // "linux", "freebsd", "openbsd", "netbsd"
		cmd = "xdg-open"
		if browser != "" {
			cmd = browser
		}
	}
	args = append(args, url)
	process := exec.Command(cmd, args...)
	if err := process.Start(); err != nil {
		return err
	}
	go func() {
		if err := process.Wait(); err != nil {
			log.Println("WWW: browser:", err)
		}
	}()
	return nil
}
