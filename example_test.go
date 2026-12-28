package hazinadb_test

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/luckybaraka/hazinadb"
)

func Example() {
	dir, err := os.MkdirTemp("", "hazinadb")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)

	db, err := hazinadb.Open(filepath.Join(dir, "shop.db"), nil)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()

	err = db.Update(func(tx *hazinadb.Tx) error {
		for _, q := range []string{
			"CREATE TABLE products (sku TEXT PRIMARY KEY, stock INT)",
			"CREATE INDEX by_stock ON products (stock)",
			"INSERT INTO products VALUES ('tea', 12), ('coffee', 3), ('sugar', 7)",
		} {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		log.Fatal(err)
	}

	res, err := db.Exec("SELECT sku, stock FROM products WHERE stock < ? ORDER BY stock", 10)
	if err != nil {
		log.Fatal(err)
	}
	for _, row := range res.Rows {
		fmt.Println(row[0], row[1])
	}
	// Output:
	// coffee 3
	// sugar 7
}
