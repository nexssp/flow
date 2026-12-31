package console

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/nexssp/kernel/xerr"
	"github.com/nexssp/kernel/xtest/ktest"

	"github.com/nexssp/flow/compiler"
)

type failingWriter struct {
	err error
}

func TestBundle_DeclaresTypedConsoleArguments(t *testing.T) {
	bundle := Bundle(nil)
	runtimeBundle := RuntimeBundle(nil)
	for name, schemas := range map[string]map[string][]compiler.ArgFieldSpec{
		"Bundle":        bundle.ArgSchemas,
		"RuntimeBundle": runtimeBundle.ArgSchemas,
	} {
		t.Run(name, func(t *testing.T) {
			ktest.RequireEqual(t, schemas["console.stderr"], []compiler.ArgFieldSpec{
				{Name: "message", Kind: compiler.ArgString},
			})
		})
	}
}

func (writer failingWriter) Write([]byte) (int, error) {
	return 0, writer.err
}

func TestStderrClassifiesUnavailableWriter(t *testing.T) {
	_, err := Library().Actions[0].DoAny(context.Background(), StderrRequest{Message: "hello"})
	if got := xerr.KindFrom(err); got != xerr.KindUnavailable {
		t.Fatalf("missing writer error kind = %q, want %q: %v", got, xerr.KindUnavailable, err)
	}
}

func TestStderrClassifiesWriteFailureAndPreservesCause(t *testing.T) {
	_, err := Library().Actions[0].DoAny(
		WithStderrWriter(context.Background(), failingWriter{err: io.ErrClosedPipe}),
		StderrRequest{Message: "hello"},
	)
	if got := xerr.KindFrom(err); got != xerr.KindUnavailable {
		t.Fatalf("write error kind = %q, want %q: %v", got, xerr.KindUnavailable, err)
	}
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("write error = %v, want wrapped %v cause", err, io.ErrClosedPipe)
	}
}
