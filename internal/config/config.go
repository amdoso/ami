package config

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

type ProjectConfig struct {
	HubURL        string   `yaml:"hubUrl"`
	ProjectCode   string   `yaml:"projectCode"`
	ServiceKey    string   `yaml:"serviceKey"`
	ServiceName   string   `yaml:"serviceName"`
	Language      string   `yaml:"language"`
	Framework     string   `yaml:"framework"`
	RepoURL       string   `yaml:"repoUrl"`
	EnvKey        string   `yaml:"envKey"`
	BaseURL       string   `yaml:"baseUrl"`
	GitBaseBranch string   `yaml:"gitBaseBranch"`
	Include       []string `yaml:"include"`
	Exclude       []string `yaml:"exclude"`
}

func Load(path string) (*ProjectConfig, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var cfg ProjectConfig
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if cfg.HubURL == "" {
		cfg.HubURL = "http://127.0.0.1:38113"
	}
	if cfg.Language == "" {
		cfg.Language = "go"
	}
	if cfg.Framework == "" {
		cfg.Framework = "gin"
	}
	return &cfg, nil
}
