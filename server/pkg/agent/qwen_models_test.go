package agent

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
)

func TestListModelsQwen(t *testing.T) {
	for _, tc := range []struct {
		name, help, list string
		want             []Model
		fallback         bool
	}{
		{
			name: "account catalog",
			help: "  --list-models  List available models",
			list: "MODEL\ncustom model (custom-provider/model-id)\nmodel-alias\ncustom model (custom-provider/model-id)\n",
			want: []Model{
				{ID: "custom-provider/model-id", Label: "custom model"},
				{ID: "model-alias", Label: "model-alias"},
			},
		},
		{name: "older CLI", help: "  --model <model>", list: "MODEL\nunexpected", fallback: true, want: []Model{}},
		{name: "unrecognized output", help: "  --list-models", list: "not a catalog", fallback: true, want: []Model{}},
		{name: "empty catalog", help: "  --list-models", list: "MODEL\n", want: []Model{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := filepath.Join(t.TempDir(), "qwen")
			writeTestExecutable(t, bin, []byte(`#!/bin/sh
[ "$1" = wrap ] || exit 1
case "$2" in
  --help) printf '%s\n' '`+tc.help+`';;
  --list-models) printf '%s\n' '`+tc.list+`';;
  *) exit 1;;
esac
`))
			got, err := ListModels(context.Background(), "qwen", NewCommand(bin, []string{"wrap"}))
			if err != nil || got.Fallback != tc.fallback || !reflect.DeepEqual(got.Models, tc.want) {
				t.Fatalf("ListModels(qwen) = %+v, %v; want models=%+v fallback=%v", got, err, tc.want, tc.fallback)
			}
		})
	}
}
