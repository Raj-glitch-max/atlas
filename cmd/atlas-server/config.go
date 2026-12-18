package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
)

// fileConfig mirrors the JSON configuration file schema loaded via -config.
// Pointer fields distinguish unset values from explicit zero/false settings so
// precedence stays flag > env > config file > default.
type fileConfig struct {
	Addr             string   `json:"addr"`
	TrustDomain      string   `json:"trustDomain"`
	Store            string   `json:"store"`
	Key              string   `json:"key"`
	APIKey           string   `json:"apiKey"`
	Grant            []string `json:"grant"`
	AllowOrigin      string   `json:"allowOrigin"`
	TrustProxy       *bool    `json:"trustProxy"`
	RateLimit        *int     `json:"rateLimit"`
	TLSCert          string   `json:"tlsCert"`
	TLSKey           string   `json:"tlsKey"`
	LogRequests      *bool    `json:"logRequests"`
	LogVerbose       *bool    `json:"logVerbose"`
	RevocationWindow string   `json:"revocationR"`
	RequirePresenter *bool    `json:"requirePresenter"`
}

func loadFileConfig(path string) (*fileConfig, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var fc fileConfig
	if err := dec.Decode(&fc); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse config %s: trailing JSON content", path)
	}
	return &fc, nil
}
