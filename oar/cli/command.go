package cli

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// RunSpec is the parsed OAR CLI `run` request used by the Go adaptors.
type RunSpec struct {
	Runtime          string
	Model            string
	Effort           string
	Resume           string
	MCPConfigPath    string
	InstructionsFile string
	Images           []string
	Prompt           string
}

// ParseRunArgs parses the OAR CLI run argument shape:
// run --json [--model M] [--effort E] [--resume ID] [--mcp-config FILE]
// [--append-system-prompt-file FILE] [--image FILE]... -- <runtime> <prompt>.
func ParseRunArgs(args []string) (RunSpec, error) {
	var spec RunSpec
	if len(args) == 0 || args[0] != "run" {
		return spec, errors.New("oar: run arguments must start with run")
	}
	i := 1
	jsonMode := false
	for i < len(args) {
		arg := args[i]
		if arg == "--" {
			i++
			break
		}
		value := func(name string) (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("oar: %s requires a value", name)
			}
			i++
			return args[i], nil
		}
		var err error
		switch arg {
		case "--json":
			jsonMode = true
		case "--model":
			spec.Model, err = value(arg)
		case "--effort":
			spec.Effort, err = value(arg)
		case "--resume":
			spec.Resume, err = value(arg)
		case "--mcp-config":
			spec.MCPConfigPath, err = value(arg)
		case "--append-system-prompt-file":
			spec.InstructionsFile, err = value(arg)
		case "--image":
			var path string
			path, err = value(arg)
			if err == nil {
				spec.Images = append(spec.Images, path)
			}
		default:
			return spec, fmt.Errorf("oar: unknown run flag %q", arg)
		}
		if err != nil {
			return spec, err
		}
		i++
	}
	if !jsonMode {
		return spec, errors.New("oar: only --json run output is supported")
	}
	if i >= len(args) {
		return spec, errors.New("oar: run requires a runtime and prompt after --")
	}
	spec.Runtime = args[i]
	i++
	if i < len(args) {
		spec.Prompt = strings.Join(args[i:], " ")
	}
	if spec.Runtime == "" {
		return spec, errors.New("oar: run runtime is required")
	}
	if spec.Prompt == "" && len(spec.Images) == 0 {
		return spec, errors.New("oar: run requires a prompt or images")
	}
	return spec, nil
}

// VirtualCommand is one parsed non-run OAR CLI command.
type VirtualCommand struct {
	Name    string
	Runtime string
	JSON    bool
	CWD     string
	Timeout time.Duration
}

// ParseVirtualCommand parses the OAR command surface shared by the Go runtimes.
func ParseVirtualCommand(args []string) (VirtualCommand, error) {
	if len(args) == 0 || args[0] == "" {
		return VirtualCommand{}, errors.New("oar: command required")
	}
	command := VirtualCommand{Name: args[0], Timeout: 15 * time.Second}
	rest := args[1:]
	switch command.Name {
	case "installation", "install", "models":
	case "account":
		if len(rest) == 0 {
			return VirtualCommand{}, errors.New("oar: account needs status, usage or login")
		}
		subcommand := rest[0]
		command.Name += " " + subcommand
		rest = rest[1:]
		if command.Name != "account status" && command.Name != "account usage" && command.Name != "account login" {
			return VirtualCommand{}, fmt.Errorf("oar: unsupported account command %q", subcommand)
		}
	default:
		return VirtualCommand{}, fmt.Errorf("oar: unsupported command %q", command.Name)
	}
	positionals := make([]string, 0, 1)
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		switch arg {
		case "--json":
			command.JSON = true
		case "--cwd":
			if i+1 >= len(rest) {
				return VirtualCommand{}, fmt.Errorf("oar: %s requires a value", arg)
			}
			i++
			command.CWD = rest[i]
		case "--timeout":
			if i+1 >= len(rest) {
				return VirtualCommand{}, fmt.Errorf("oar: %s requires a value", arg)
			}
			i++
			millis, err := strconv.Atoi(rest[i])
			if err != nil || millis <= 0 {
				return VirtualCommand{}, fmt.Errorf("oar: invalid --timeout value %q", rest[i])
			}
			command.Timeout = time.Duration(millis) * time.Millisecond
		default:
			if strings.HasPrefix(arg, "-") {
				return VirtualCommand{}, fmt.Errorf("oar: unknown flag %q", arg)
			}
			positionals = append(positionals, arg)
		}
	}
	switch command.Name {
	case "installation":
		if len(positionals) > 1 {
			return VirtualCommand{}, errors.New("oar: installation accepts at most one runtime")
		}
	case "install", "models", "account login":
		if len(positionals) != 1 {
			return VirtualCommand{}, fmt.Errorf("oar: %s requires one runtime", command.Name)
		}
	case "account status", "account usage":
		if len(positionals) > 1 {
			return VirtualCommand{}, fmt.Errorf("oar: %s accepts at most one runtime", command.Name)
		}
	}
	if len(positionals) == 1 {
		command.Runtime = positionals[0]
	}
	return command, nil
}

// WithRuntime returns a copy of the command with a selected runtime.
func (c VirtualCommand) WithRuntime(runtimeID string) VirtualCommand {
	c.Runtime = runtimeID
	return c
}
