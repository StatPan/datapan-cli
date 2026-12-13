// Command check-release-build verifies the embedded versions of the two CLI
// executables before they are packaged. It does not execute either binary.
package main

import (
	"encoding/json"
	"fmt"
	"go/version"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
)

const (
	commandPrefix = "github.com/StatPan/datapan-cli/cmd/"
	minGo         = "go1.26.10"
	textModule    = "golang.org/x/text"
	minText       = "v0.41.0"
	netModule     = "golang.org/x/net"
	minNet        = "v0.64.0"
)

// Accept only canonical stable releases, not prereleases, pseudo-versions,
// or custom toolchains. Their version strings do not prove the release fixes.
var releaseVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func validateEvidence(evidence []byte, command string) (string, string, error) {
	var info debug.BuildInfo
	if err := json.Unmarshal(evidence, &info); err != nil {
		return "", "", fmt.Errorf("missing or invalid go version -m JSON: %w", err)
	}
	if want := commandPrefix + command; info.Path != want {
		return "", "", fmt.Errorf("command path %q, want %q", info.Path, want)
	}
	if !atLeastRelease(info.GoVersion, minGo, "go") {
		return "", "", fmt.Errorf("Go version %q must be a stable release >= %s", info.GoVersion, minGo)
	}

	var text, net *debug.Module
	for _, dep := range info.Deps {
		if dep == nil {
			return "", "", fmt.Errorf("invalid null dependency record")
		}
		if dep.Path == netModule {
			if net != nil {
				return "", "", fmt.Errorf("duplicate %s dependency", netModule)
			}
			net = dep
		}
		if dep.Path == textModule {
			if text != nil {
				return "", "", fmt.Errorf("duplicate %s dependency", textModule)
			}
			text = dep
		}
	}
	if text == nil {
		return "", "", fmt.Errorf("missing %s dependency", textModule)
	}
	if text.Replace != nil {
		return "", "", fmt.Errorf("%s dependency is replaced by %q", textModule, text.Replace.Path)
	}
	if !atLeastRelease(text.Version, minText, "v") {
		return "", "", fmt.Errorf("%s version %q must be a stable release >= %s", textModule, text.Version, minText)
	}
	if net == nil {
		return "", "", fmt.Errorf("missing %s dependency", netModule)
	}
	if net.Replace != nil {
		return "", "", fmt.Errorf("%s dependency is replaced by %q", netModule, net.Replace.Path)
	}
	if !atLeastRelease(net.Version, minNet, "v") {
		return "", "", fmt.Errorf("%s version %q must be a stable release >= %s", netModule, net.Version, minNet)
	}
	return info.GoVersion, text.Version, nil
}

func atLeastRelease(actual, minimum, prefix string) bool {
	number, ok := strings.CutPrefix(actual, prefix)
	// Stable releases in both schemes have three comparable numeric components.
	return ok && releaseVersion.MatchString(number) &&
		version.Compare("go"+number, "go"+strings.TrimPrefix(minimum, prefix)) >= 0
}

func checkBinary(binary, command string) error {
	path, err := filepath.Abs(binary)
	if err != nil {
		return err
	}
	file, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !file.Mode().IsRegular() {
		return fmt.Errorf("not a regular file")
	}
	out, err := exec.Command("go", "version", "-m", "-json", path).Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok && len(exit.Stderr) != 0 {
			return fmt.Errorf("go version -m: %w: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
		return fmt.Errorf("go version -m: %w", err)
	}
	toolchain, text, err := validateEvidence(out, command)
	if err != nil {
		return err
	}
	fmt.Printf("%s: verified %s, %s %s and %s >= %s\n", binary, toolchain, textModule, text, netModule, minNet)
	return nil
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: check-release-build <datapan-binary> <dp-binary>")
		os.Exit(2)
	}
	for i, command := range []string{"datapan", "dp"} {
		binary := os.Args[i+1]
		if err := checkBinary(binary, command); err != nil {
			fmt.Fprintf(os.Stderr, "%s: %v\n", binary, err)
			os.Exit(1)
		}
	}
}
