package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/nexssp/kernel/observe"
)

var errGeneratedTraceFailed = errors.New("action failed")

type generatedObserverRecord struct {
	action   string
	duration time.Duration
	failed   bool
}

type generatedObserver struct {
	out       io.Writer
	verbosity int

	mu             sync.Mutex
	outputMu       sync.Mutex
	records        []generatedObserverRecord
	droppedRecords uint64
}

func newGeneratedObserver(out io.Writer, verbosity int) *generatedObserver {
	if out == nil {
		out = io.Discard
	}
	return &generatedObserver{out: out, verbosity: verbosity}
}

func (o *generatedObserver) Emit(_ context.Context, event observe.Event) {
	if o == nil || (event.Kind != observe.KindSuccess && event.Kind != observe.KindError) {
		return
	}
	o.mu.Lock()
	if len(o.records) == observerRecordCapacity {
		copy(o.records, o.records[1:])
		o.records[len(o.records)-1] = generatedObserverRecord{action: event.Action, duration: event.Duration, failed: event.Kind == observe.KindError}
		o.droppedRecords++
	} else {
		o.records = append(o.records, generatedObserverRecord{action: event.Action, duration: event.Duration, failed: event.Kind == observe.KindError})
	}
	o.mu.Unlock()

	var output strings.Builder
	if o.verbosity == 2 || o.verbosity >= 3 {
		status := "✓"
		if event.Kind == observe.KindError {
			status = "✗"
		}
		fmt.Fprintf(&output, "  %s %-30s %s\n", status, event.Action, FormatDuration(event.Duration))
	}
	if o.verbosity >= 3 {
		fmt.Fprintln(&output, "      in:  <omitted; intermediate payload>")
		if event.Kind == observe.KindError {
			fmt.Fprintln(&output, "      err: <omitted; intermediate error>")
		} else {
			fmt.Fprintln(&output, "      out: <omitted; intermediate payload>")
		}
	}
	if output.Len() > 0 {
		o.outputMu.Lock()
		fmt.Fprint(o.out, output.String())
		o.outputMu.Unlock()
	}
}

func (o *generatedObserver) PrintSummary(w io.Writer) {
	if o == nil {
		return
	}
	o.mu.Lock()
	records := append([]generatedObserverRecord(nil), o.records...)
	droppedRecords := o.droppedRecords
	o.mu.Unlock()
	if len(records) == 0 {
		return
	}
	summary := make([]Record, len(records))
	for index, record := range records {
		summary[index] = Record{Action: record.action, Duration: record.duration}
		if record.failed {
			summary[index].Err = errGeneratedTraceFailed
		}
	}
	writeObserverSummary(w, summary, droppedRecords)
}

// ActionNames returns the recorded action history in execution order.
func (o *generatedObserver) ActionNames() []string {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.records) == 0 {
		return nil
	}
	names := make([]string, len(o.records))
	for index, record := range o.records {
		names[index] = record.action
	}
	return names
}

// ActionNamesComplete reports whether ActionNames contains the complete run history.
func (o *generatedObserver) ActionNamesComplete() bool {
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.droppedRecords == 0
}
