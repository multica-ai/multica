package agent

import (
	"path/filepath"
	"testing"
)

func TestQoderConfigDir(t *testing.T) {
	home, inheritedConfig, taskConfig, cwd := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("QODER_CONFIG_DIR", inheritedConfig)
	for _, tt := range []struct {
		name      string
		overrides map[string]string
		args      []string
		want      string
		wantErr   bool
	}{
		{name: "inherited config", want: inheritedConfig},
		{name: "task config", overrides: map[string]string{"QODER_CONFIG_DIR": taskConfig}, want: taskConfig},
		{name: "empty config uses home", overrides: map[string]string{"QODER_CONFIG_DIR": ""}, want: filepath.Join(home, ".qoder")},
		{name: "child home", overrides: map[string]string{"QODER_CONFIG_DIR": "", "HOME": taskConfig, "USERPROFILE": taskConfig}, want: filepath.Join(taskConfig, ".qoder")},
		{name: "relative environment", overrides: map[string]string{"QODER_CONFIG_DIR": "../config"}, want: filepath.Join(filepath.Dir(cwd), "config")},
		{name: "CLI override", args: []string{"--config-dir", taskConfig}, want: taskConfig},
		{name: "CLI equals", args: []string{"--config-dir=" + taskConfig}, want: taskConfig},
		{name: "quoted CLI value", args: []string{"--config-dir", "\"" + taskConfig + "\""}, want: taskConfig},
		{name: "quoted CLI equals", args: []string{"--config-dir='" + taskConfig + "'"}, want: taskConfig},
		{name: "quoted CLI argument", args: []string{"\"--config-dir=" + taskConfig + "\""}, want: taskConfig},
		{name: "relative CLI", args: []string{"--config-dir", "config"}, want: filepath.Join(cwd, "config")},
		{name: "argument terminator", args: []string{"--", "--config-dir", taskConfig}, want: inheritedConfig},
		{name: "missing argument", args: []string{"--config-dir"}, wantErr: true},
		{name: "flag instead of argument", args: []string{"--config-dir", "--acp"}, wantErr: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := QoderConfigDir(tt.overrides, tt.args, cwd)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Fatalf("QoderConfigDir() = %q, %v; want %q, error=%v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}
