package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joho/godotenv"
)

func loadDotenv() (string, bool, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", false, err
	}
	path := filepath.Join(filepath.Dir(exe), ".env")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, false, nil
	}
	if err != nil {
		return path, false, err
	}
	return path, true, applyDotenv(string(data))
}

func applyDotenv(data string) error {
	values, err := godotenv.Unmarshal(strings.TrimPrefix(data, "\uFEFF"))
	if err != nil {
		// Parser errors can contain the entire line, including credentials.
		return errors.New("invalid .env file, expected UTF-8 KEY=value lines")
	}
	for key, value := range values {
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err = os.Setenv(key, value); err != nil {
			return fmt.Errorf("cannot set .env variable %s", key)
		}
	}
	return nil
}
