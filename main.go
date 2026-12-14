package main

import (
	"log"

	"huikan/internal/workbench"
)

func main() {
	if err := workbench.Run(); err != nil {
		log.Fatal(err)
	}
}
