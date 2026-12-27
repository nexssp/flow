package cli

import (
	"flag"
	"fmt"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func runInit(args []string) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	isBundle := fs.Bool("bundle", false, "scaffold a nexssflow extension bundle instead of a full project")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	target := "."
	if len(fs.Args()) > 0 && strings.TrimSpace(fs.Args()[0]) != "" {
		target = strings.TrimSpace(fs.Args()[0])
	}

	if *isBundle || target == "nexssflow" || strings.HasPrefix(target, "nexssflow") {
		return scaffoldBundle(target)
	}

	return scaffoldProject(target)
}

func scaffoldProject(targetDir string) int {
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fatalf("init: create directory %s: %v", targetDir, err)
	}

	workflowPath := filepath.Join(targetDir, "workflow.nflow")
	helpersDir := filepath.Join(targetDir, "helpers")
	helperPath := filepath.Join(helpersDir, "library.go")
	readmePath := filepath.Join(targetDir, "README.md")
	existingTargets := make([]string, 0, 3)
	workflowExists := false
	for _, path := range []string{workflowPath, helperPath, readmePath} {
		if _, err := os.Lstat(path); err == nil {
			existingTargets = append(existingTargets, path)
			if path == workflowPath {
				workflowExists = true
			}
		} else if !os.IsNotExist(err) {
			return fatalf("init: inspect project target %s: %v", path, err)
		}
	}
	if workflowExists {
		fmt.Fprintf(os.Stderr, "⚠️  workflow.nflow already exists in %s\n", targetDir)
		return 0
	}
	if len(existingTargets) > 0 {
		return fatalf("init: existing project targets conflict; refusing to overwrite: %s", strings.Join(existingTargets, ", "))
	}

	helperCode := `package helpers

import (
	"context"
	"fmt"
	"strings"

	"github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

const ID = "helpers"

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(opts map[string]string) compiler.Bundle {
	prefix := opts["prefix"]
	if prefix == "" {
		prefix = "FLOW"
	}

	formatAction := action.New("helpers.format", func(_ context.Context, in map[string]any) (map[string]any, error) {
		text, _ := in["text"].(string)
		return map[string]any{
			"formatted": fmt.Sprintf("[%s] %s", prefix, strings.ToUpper(text)),
			"length":    len(text),
		}, nil
	}).Description("Format input text with prefix").Build()

	return compiler.Bundle{
		ID: ID,
		Libraries: []action.Library{
			{
				Name:    ID,
				Actions: []action.AnyAction{formatAction},
			},
		},
	}
}
`

	workflowContent := `@description "Modern Starter Workflow: Pipelines, Parallelism & Assertions"

# Attach local extension bundle
@require ./helpers {
    prefix: "DEMO"
}

@assert: result.length == 16
@assert: result.status == "verified"

# 1. Initialize state
{ text: "hello nexss flow" }

# 2. Execute local extension action
-> helpers.format

# 3. Parallel verification and state projection
-> {
    formatted: .formatted,
    length:    .length,
    status:    "verified"
}
`

	projectName := filepath.Base(targetDir)
	if projectName == "." {
		if cwd, err := os.Getwd(); err == nil {
			projectName = filepath.Base(cwd)
		}
	}
	readmeContent := fmt.Sprintf(`# %s

Starter Nexss Flow project created with `+"`nflow init`"+`.

## Run

`+"```powershell"+`
nflow run workflow.nflow -v
`+"```"+`
`, projectName)
	if err := os.MkdirAll(helpersDir, 0o755); err != nil {
		return fatalf("init: create directory %s: %v", helpersDir, err)
	}
	if err := writeScaffoldFiles([]scaffoldFile{
		{path: helperPath, content: []byte(helperCode)},
		{path: workflowPath, content: []byte(workflowContent)},
		{path: readmePath, content: []byte(readmeContent)},
	}); err != nil {
		return fatalf("init: write project files: %v", err)
	}

	fmt.Printf("✓ nflow: created project in %s\n\n", targetDir)
	fmt.Printf("  Quick start:\n")
	if targetDir != "." {
		fmt.Printf("    cd %s\n", targetDir)
	}
	fmt.Printf("    nflow run workflow.nflow -v\n\n")
	return 0
}

type scaffoldFile struct {
	path    string
	content []byte
}

func writeScaffoldFiles(files []scaffoldFile) error {
	created := make([]string, 0, len(files))
	rollback := func() {
		for index := range slices.Backward(created) {
			_ = os.Remove(created[index])
		}
	}
	for _, file := range files {
		output, err := os.OpenFile(file.path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			rollback()
			return fmt.Errorf("create %s: %w", file.path, err)
		}
		created = append(created, file.path)
		if _, err := output.Write(file.content); err != nil {
			_ = output.Close()
			rollback()
			return fmt.Errorf("write %s: %w", file.path, err)
		}
		if err := output.Close(); err != nil {
			rollback()
			return fmt.Errorf("close %s: %w", file.path, err)
		}
	}
	return nil
}

func scaffoldBundle(targetDir string) int {
	if targetDir == "." {
		targetDir = "nexssflow"
	}
	pkgName := filepath.Base(targetDir)
	if !token.IsIdentifier(pkgName) {
		return fatalf("init --bundle: directory name %q is not a valid Go package identifier", pkgName)
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fatalf("init --bundle: create directory %s: %v", targetDir, err)
	}

	targetFile := filepath.Join(targetDir, "library.go")
	if _, err := os.Stat(targetFile); err == nil {
		fmt.Fprintf(os.Stderr, "⚠️  %s already exists\n", targetFile)
		return 0
	}

	idName := pkgName
	if idName == "nexssflow" {
		if cwd, err := os.Getwd(); err == nil {
			idName = filepath.Base(cwd)
		}
	}

	content := bundleScaffoldSource(pkgName, idName)

	if err := os.WriteFile(targetFile, []byte(content), 0o600); err != nil {
		return fatalf("init --bundle: write %s: %v", targetFile, err)
	}

	fmt.Printf("✓ nflow: created extension bundle in %s\n", targetFile)
	return 0
}

func bundleScaffoldSource(pkgName, idName string) string {
	return fmt.Sprintf(`package %s

import (
	"context"

	compiler "github.com/nexssp/flow/compiler"
	"github.com/nexssp/kernel/action"
)

const ID = %q

func init() {
	compiler.Register(ID, Bundle)
}

func Bundle(opts map[string]string) compiler.Bundle {
	runAction := action.New(%q, func(ctx context.Context, in map[string]any) (map[string]any, error) {
		return map[string]any{
			"status":   "ok",
			"received": in,
		}, nil
	}).Description("Extension action for " + ID).Build()

	return compiler.Bundle{
		ID: ID,
		Libraries: []action.Library{
			{
				Name:    ID,
				Actions: []action.AnyAction{runAction},
			},
		},
	}
}
	`, pkgName, idName, idName+".run")
}
