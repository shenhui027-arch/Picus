// Package catalogtest provides test helpers for file-backed catalogs.
package catalogtest

import (
	"fmt"
	"testing"

	"picus/internal/catalog"
)

// RunSamples checks every sample in every file in a named subtest.
// An empty catalog or a built-in file without samples fails: every entry carries its own examples.
func RunSamples[T, S any](t *testing.T, files []catalog.File[T], samples func(T) []S, check func(S) error) {
	t.Helper()
	for _, problem := range Missing(files, samples) {
		t.Error(problem)
	}
	for _, file := range files {
		for i, sample := range samples(file.Value) {
			t.Run(fmt.Sprintf("%s/samples[%d]", file.Name, i), func(t *testing.T) {
				if err := check(sample); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

// Missing reports an empty catalog and every file that has no samples.
func Missing[T, S any](files []catalog.File[T], samples func(T) []S) []string {
	if len(files) == 0 {
		return []string{"目录为空：没有加载到任何文件"}
	}
	var out []string
	for _, file := range files {
		if len(samples(file.Value)) == 0 {
			out = append(out, file.Name+"：缺少 samples")
		}
	}
	return out
}
