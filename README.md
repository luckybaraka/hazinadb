# HazinaDB

[![ci](https://github.com/luckybaraka/hazinadb/actions/workflows/ci.yml/badge.svg)](https://github.com/luckybaraka/hazinadb/actions/workflows/ci.yml)

HazinaDB is a relational database written from scratch in Go. It stores tables in a single file, survives crashes, runs concurrent transactions and speaks a small SQL dialect. It has no dependencies outside the Go standard library. *Hazina* is Swahili for treasure.

| | |
|---|---|
| **Storage** | Copy-on-write B+tree with 4 KiB checksummed pages |
| **Durability** | Atomic commits, tested by simulating a crash after every file operation |
| **Transactions** | Serializable, with readers and writers that do not block each other |
| **Queries** | SQL parser, type checker, planner with secondary indexes, `EXPLAIN` |
| **Size** | About 4,800 lines of Go and 2,400 lines of tests |

For a guided explanation with diagrams, read [How a Database Works, From the Disk Up](https://luckybaraka.github.io/posts/how-a-database-works/). It builds the engine up one problem at a time, from `fsync` to SQL.

## Try it

You need Go 1.25 or later on Linux or macOS.

```console
$ git clone https://github.com/luckybaraka/hazinadb && cd hazinadb
$ make build
$ ./bin/hazinadb library.db
hazinadb> CREATE TABLE books (id INT PRIMARY KEY, title TEXT, year INT);
hazinadb> CREATE INDEX by_year ON books (year);
hazinadb> INSERT INTO books VALUES (1, 'Petals of Blood', 1977), (2, 'Dust', 2014), (3, 'The River Between', 1965);
3 rows changed
hazinadb> SELECT title, year FROM books WHERE year > 1970 ORDER BY year DESC;
title            year
Dust             2014
Petals of Blood  1977
hazinadb> EXPLAIN SELECT title, year FROM books WHERE year > 1970 ORDER BY year DESC;
plan
range on books using index by_year (year > 1970), descending, filter
```

Or use it as a library:

```go
db, err := hazinadb.Open("shop.db", nil)
if err != nil {
	log.Fatal(err)
}
defer db.Close()

// Both updates are stored, or neither is. Conflicts are retried.
err = db.Update(func(tx *hazinadb.Tx) error {
	if _, err := tx.Exec("UPDATE accounts SET balance = balance - ? WHERE id = ?", 50, 1); err != nil {
		return err
	}
	_, err := tx.Exec("UPDATE accounts SET balance = balance + ? WHERE id = ?", 50, 2)
	return err
})
```

## How it fits together

Each layer uses only the ones below it.

```mermaid
flowchart TD
    A["Shell and Go API<br/><code>cmd/hazinadb, hazinadb.go</code>"] --> B
    B["SQL: parse, check types, plan, execute<br/><code>internal/sql</code>"] --> C
    C["Tables, indexes, catalog<br/><code>internal/table, internal/tuple</code>"] --> D
    D["Key-value transactions<br/><code>internal/kv</code>"] --> E
    D --> F
    E["B+tree<br/><code>internal/btree</code>"]
    F["Pages, snapshots, atomic commit<br/><code>internal/pager</code>"] --> G[("one file")]
```

Take `SELECT title FROM books WHERE year = 2014`:

1. **sql** parses the text, checks that `year` can be compared with a number, and sees that the index `by_year` narrows the search.
2. **table** turns `year = 2014` into a range of index keys. Each key it finds holds the primary key of a row, which it then looks up.
3. **kv** serves both reads from the snapshot taken when the transaction began, combined with the transaction's own writes.
4. **btree** walks from the root page to the right leaf.
5. **pager** returns each page from a memory map after verifying its checksum.

A write takes the same path down, but stays in memory until commit.

## Chapter by chapter

The project follows the order of [Build Your Own Database From Scratch in Go](https://build-your-own.org/database/) by James Smith. Chapters 1 to 7 are free to read online. Chapters 8 to 14 are in the paid edition, so those parts take only the topic from the book and have their own design. No code is copied from the book, and the tables below show where the design departs from it.

### Part 1: storage engine

| Chapter | What I built | Where it differs from the book |
|---|---|---|
| **1. From files to databases** | New databases are written to a temporary file, synced, linked into place, and the directory is synced too. [`pager/file.go`](internal/pager/file.go) | |
| **2. Indexing data structures** | A B+tree, because sorted keys serve both lookups and ranges. | |
| **3. B-tree and crash recovery** | Copy-on-write: an update writes new pages and leaves the old tree intact. [`btree/tree.go`](internal/btree/tree.go) | |
| **4. Node format and insertion** | Binary node layout, and splits by size into two or three pages. [`btree/node.go`](internal/btree/node.go), [`split.go`](internal/btree/split.go) | Pages carry a CRC-32C checksum. No dummy first key is needed. |
| **5. Deletion and testing** | Merging of small nodes, and random operations compared against a Go map. [`btree/delete.go`](internal/btree/delete.go) | A checker walks the tree to verify order, depth and leaked pages. |
| **6. Append-only KV store** | Commit in two phases: sync the pages, then the meta page that points to them. [`pager/writer.go`](internal/pager/writer.go) | Two meta slots take turns, so a torn meta write cannot destroy the database. |
| **7. Free list** | A queue of released pages stored in the file itself. [`pager/freelist.go`](internal/pager/freelist.go) | Each entry records a version, so pages that a reader still needs are not reused. |

### Part 2: relational database

| Chapter | What I built | Main decision |
|---|---|---|
| **8. Tables on KV** | Typed rows, a catalog, and an encoding whose bytes sort like the values. [`tuple/tuple.go`](internal/tuple/tuple.go), [`table/row.go`](internal/table/row.go) | With the right encoding, the B+tree needs no knowledge of types. |
| **9. Range queries** | Cursors that move in both directions. [`btree/cursor.go`](internal/btree/cursor.go), [`table/scan.go`](internal/table/scan.go) | `ORDER BY ... DESC` can read an index backwards instead of sorting. |
| **10. Secondary indexes** | Indexes that are filled on creation and kept up to date. [`table/index.go`](internal/table/index.go) | Index keys end with the primary key, so they are always unique. |
| **11. Atomic transactions** | Writes are buffered in an in-memory B+tree until commit. [`kv/tx.go`](internal/kv/tx.go) | The same tree code runs on disk and in memory. |
| **12. Concurrency control** | Snapshots for readers and conflict detection for writers. [`kv/kv.go`](internal/kv/kv.go) | Ranges are tracked as well as keys, which rules out write skew and phantom rows. |
| **13. SQL parser** | A hand-written tokenizer and recursive descent parser. [`sql/parser.go`](internal/sql/parser.go) | Nesting and query size are limited, because query text may be hostile. |
| **14. Query language** | Type checks, a planner and an executor. [`sql/plan.go`](internal/sql/plan.go), [`exec.go`](internal/sql/exec.go) | Types are checked before a query runs, not when a bad row turns up. |

## How I know it works

- **Crashes.** The tests record every write and sync of a workload, cut the power after each one, and lose or tear the unsynced writes at random. Every resulting file must open to a complete version that is no older than the last successful commit.
- **Indexes.** 1,500 random queries run on two copies of a table, one with indexes and one without. The results must match.
- **Transactions.** Concurrent transfers move money between accounts while readers check that the total never changes, under Go's race detector.
- **Bad input.** Fuzz tests cover the parser and the decoders for pages, rows and table definitions.

Run them with `make check`, and the fuzz tests with `make fuzz`. [docs/testing.md](docs/testing.md) has the details.

## Performance

Measured with `make bench` on a laptop (Intel i5-8250U) and a table of 10,000 rows. Times include parsing the SQL.

| Operation | Time |
|---|---|
| Look up one row by primary key | 11 µs |
| Same, on 8 threads | 4 µs per lookup |
| Fetch 100 rows through an index | 0.3 ms |
| Scan 10,000 rows with a filter | 6 ms |
| Insert 1,000 rows in one transaction, fsync off | 43 ms |

A durable commit waits for two fsyncs, so its speed is that of the disk. On this laptop it took between 0.1 and 0.7 seconds. Grouping changes into one transaction matters more than anything else for write speed.

## Limits

These were left out to keep the project focused:

- No joins, aggregates, `NULL` or `ALTER TABLE`. The [SQL reference](docs/sql.md) lists what is supported.
- A key holds up to 1,000 bytes, and the other columns of a row up to 3,000.
- One process at a time can open a file.
- Query results and uncommitted changes are held in memory.

## Repository guide

```text
hazinadb.go, session.go   public Go API
cmd/hazinadb/             command-line shell
internal/btree/           B+tree
internal/pager/           file, snapshots, commits, free list
internal/kv/              transactions
internal/tuple/           order-preserving encoding
internal/table/           rows, indexes, catalog
internal/sql/             tokenizer, parser, planner, executor
docs/                     design documents
```

| Document | Answers |
|---|---|
| [Architecture](docs/architecture.md) | What does each layer do, and why is it built that way? |
| [File format](docs/file-format.md) | What is in the file, byte by byte? |
| [Transactions](docs/transactions.md) | How do commits, crashes and conflicts work? |
| [SQL reference](docs/sql.md) | Which statements and types are supported? |
| [Testing](docs/testing.md) | How is each guarantee checked? |

## Author

Lucky Baraka ([@luckybaraka](https://github.com/luckybaraka))
