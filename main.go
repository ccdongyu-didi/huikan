package main

import (
	"log"
	"os"

	"huikan/internal/app"
)

func main() {
	run := app.Run
	if len(os.Args) > 1 {
		switch {
		case len(os.Args) == 2 && os.Args[1] == "migrate-sqlite":
			run = app.MigrateSQLite
		case len(os.Args) == 3 && os.Args[1] == "schedule-restore-begin":
			run = func() error { return app.BeginRestore(os.Args[2]) }
		case len(os.Args) == 2 && os.Args[1] == "schedule-restore-finish":
			run = app.FinishRestore
		default:
			log.Fatal("usage: huikan [migrate-sqlite | schedule-restore-begin all|trades|folder | schedule-restore-finish]")
		}
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
