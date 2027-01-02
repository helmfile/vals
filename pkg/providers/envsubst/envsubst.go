package envsubst

import (
	"strings"

	envSubst "github.com/a8m/envsubst"
	"go.yaml.in/yaml/v4"

	"github.com/helmfile/vals/pkg/api"
)

type provider struct {
	// mustExist makes a reference to an unset variable an error instead of an empty string
	mustExist bool
}

func New(cfg api.StaticConfig) *provider {
	p := &provider{}
	p.mustExist = cfg.String("must_exist") == "true"
	return p
}

func (p *provider) GetString(key string) (string, error) {
	key = strings.TrimSuffix(key, "/")
	key = strings.TrimSpace(key)

	str, err := envSubst.StringRestricted(key, p.mustExist, false)
	if err != nil {
		return "", err
	}
	return str, nil
}

func (p *provider) GetStringMap(key string) (map[string]any, error) {
	key = strings.TrimSuffix(key, "/")
	key = strings.TrimSpace(key)

	bs, err := envSubst.BytesRestricted([]byte(key), p.mustExist, false)
	if err != nil {
		return nil, err
	}

	m := map[string]any{}
	if err := yaml.Unmarshal(bs, &m); err != nil {
		return nil, err
	}
	return m, nil
}
