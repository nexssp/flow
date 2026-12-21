package io

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/nexssp/kernel/action"
	"github.com/nexssp/kernel/xerr"
)

// ReadFileRequest identifies the text file to read.
type ReadFileRequest struct {
	Path string `json:"path" validate:"required"`
}

// ReadFileResult preserves the exact file text.
type ReadFileResult struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Bytes   int    `json:"bytes"`
}

// ReadFileAction reads a whole text file without trimming or normalizing it.
var ReadFileAction = action.New("io.read_file", readFile).
	Description("Read a text file as exact content without line or whitespace normalization").
	Tag("io", "file", "text").
	Build()

func readFile(ctx context.Context, req ReadFileRequest) (ReadFileResult, error) {
	if err := ctx.Err(); err != nil {
		return ReadFileResult{}, err
	}
	content, err := os.ReadFile(req.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ReadFileResult{}, xerr.NotFound(fmt.Sprintf("io.read_file: file %q not found", req.Path), err)
		}
		return ReadFileResult{}, xerr.Internal(fmt.Sprintf("io.read_file: read %q", req.Path), err)
	}
	return ReadFileResult{Path: req.Path, Content: string(content), Bytes: len(content)}, nil
}
