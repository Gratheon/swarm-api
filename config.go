package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/spf13/viper"
)

func readConfig() {
	viper.AutomaticEnv()

	configFileName := "config." + os.Getenv("ENV_ID")
	if os.Getenv("NATIVE") == "1" {
		configFileName = "config.native"
	}

	viper.SetConfigName(configFileName)
	viper.SetConfigType("json")
	viper.AddConfigPath("./config")
	viper.AddConfigPath(".")

	err := viper.ReadInConfig()
	var notFound viper.ConfigFileNotFoundError
	if errors.As(err, &notFound) {
		if viper.GetString("db_dsn") == "" {
			panic(fmt.Errorf("no %s.json and no DB_DSN env var: run via `fnox exec -- ...` (see README)", configFileName))
		}
		return
	}
	if err != nil {
		panic(fmt.Errorf("fatal error config file: %w", err))
	}
}
