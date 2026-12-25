//go:build ignore

// Generate into staging and rename complete files. Windows source indexers can
// keep mapped sections open, which prevents the default generator truncation.
package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"entgo.io/ent/entc"
	"entgo.io/ent/entc/gen"
)

func main() {
	stage, err := os.MkdirTemp("../runtime", "entgen-")
	must(err)
	defer os.RemoveAll(stage)
	must(entc.Generate("./schema", &gen.Config{Target: stage, Package: "server/ent", Features: []gen.Feature{gen.FeatureUpsert, gen.FeatureLock}}))
	must(filepath.WalkDir(stage, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(stage, path)
		if err != nil {
			return err
		}
		target := filepath.Join(".", rel)
		if err = os.MkdirAll(filepath.Dir(target), 0755); err != nil {
			return err
		}
		if err = keepRawMessage(path); err != nil {
			return err
		}
		return os.Rename(path, target)
	}))
}

// keepRawMessage 把较新 Go 生成的 jsontext.Value 写回 json.RawMessage。
// Go 1.25 以后 RawMessage 是 jsontext.Value 的别名，ent 会解析到底层名字；本仓库 go.mod 与 CI 是 1.24，没有那个包，提交上去编译不过。
func keepRawMessage(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(raw, []byte(jsontextImport)) {
		return err
	}
	raw = bytes.ReplaceAll(raw, []byte("jsontext.Value"), []byte("json.RawMessage"))
	if bytes.Contains(raw, []byte("\t\"encoding/json\"\n")) {
		raw = bytes.Replace(raw, []byte(jsontextImport), nil, 1)
	} else {
		raw = bytes.Replace(raw, []byte(jsontextImport), []byte("\t\"encoding/json\"\n"), 1)
	}
	return os.WriteFile(path, raw, 0644)
}

const jsontextImport = "\t\"encoding/json/jsontext\"\n"

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
