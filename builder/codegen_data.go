package builder

import (
	"sort"

	flowdata "github.com/nexssp/flow/extensions/data"
)

type generatedDataDataset struct {
	Name   string
	Source string
}

func generatedDataDatasets(meta map[string]any) []generatedDataDataset {
	declared := flowdata.DatasetsFromMeta(meta)
	if len(declared) == 0 {
		return nil
	}
	names := make([]string, 0, len(declared))
	for name := range declared {
		names = append(names, name)
	}
	sort.Strings(names)
	datasets := make([]generatedDataDataset, 0, len(names))
	for _, name := range names {
		dataset := declared[name]
		datasets = append(datasets, generatedDataDataset{Name: dataset.Name, Source: dataset.Source})
	}
	return datasets
}
