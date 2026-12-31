// Probe rows counts the rows of a SQLite file that mention an id in any
// column, for #544's spec. It prints one "table count" line per table that
// has some.
package main

import (
	"fmt"
	"log"
	"os"
	"strings"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func main() {
	path, id := os.Args[1], os.Args[2]
	db, err := gorm.Open(sqlite.Open(path+"?mode=ro&_busy_timeout=5000"), &gorm.Config{})
	if err != nil {
		log.Fatal(err)
	}
	var tables []string
	if err := db.Raw("SELECT name FROM sqlite_master WHERE type = 'table'").Scan(&tables).Error; err != nil {
		log.Fatal(err)
	}
	for _, t := range tables {
		var rows []map[string]any
		if err := db.Table(t).Find(&rows).Error; err != nil {
			log.Fatal(err)
		}
		n := 0
		for _, r := range rows {
			if strings.Contains(fmt.Sprint(r), id) {
				n++
			}
		}
		if n > 0 {
			fmt.Println(t, n)
		}
	}
}
