package main

import (
	"log"
	"os"

	"huikan/internal/app"
)

func main() {
	run := app.Run
	if len(os.Args) > 1 {
		if len(os.Args) != 2 || os.Args[1] != "migrate-sqlite" {
			log.Fatal("usage: huikan [migrate-sqlite]")
		}
		run = app.MigrateSQLite
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
