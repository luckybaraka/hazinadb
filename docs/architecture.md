# Architecture

## What a database adds to a file

A program can save data with a plain file, but three problems appear as soon as the data matters:

- **Crashes.** A file that is overwritten in place can end up half old and half new.
- **Durability.** After a write returns, the data may still be only in the memory of the operating system. A database has to know when it has reached the disk, which means calling `fsync` and ordering writes around it.
- **Size and concurrency.** Data should not have to fit in memory, and several users should be able to work at once without seeing each other's unfinished changes.

HazinaDB solves these in the lower layers, so the SQL layer never has to think about them.

## Layers

| Package | Provides | Relies on |
|---|---|---|
| `hazinadb` | Public API, retries, sessions | `sql`, `kv` |
| `internal/sql` | Statements to results | `table` |
| `internal/table` | Rows, indexes, catalog | `kv`, `tuple` |
| `internal/tuple` | Values to sortable bytes and back | nothing |
| `internal/kv` | Serializable key-value transactions | `btree`, `pager` |
| `internal/pager` | Snapshots and atomic page commits | the file |
| `internal/btree` | Sorted map over pages | an interface that loads and allocates pages |

The B+tree does not know where its pages live. It asks a small `Store` interface to read, allocate and free them. The pager implements that interface for the file. An in-memory version holds the uncommitted writes of a transaction and also makes the tree easy to test.

## B+tree

Values are stored in leaves only. Internal nodes hold child page numbers and the first key of each child.

**Copy-on-write.** Changing a leaf writes a new leaf, then a new copy of each node up to the root. The result is a new root, and the old root still describes the old tree. This one property gives the database both crash safety and snapshots.

**Splitting.** Keys and values vary in length, so a node is split by size, not by count. Two pages are usually enough. A large value landing in the middle of a full leaf can need three.

**Merging.** After a delete, a node at or below a quarter of a page is merged into a neighbour if both fit in one page. The low threshold avoids splitting and merging the same pages repeatedly.

## Pager

The file is an array of 4 KiB pages. Reads go through read-only memory maps of 64 MiB each. More maps are added as the file grows, and existing ones never move, so readers are not disturbed. Writes use ordinary write calls.

Copy-on-write releases pages with every commit. The free list keeps them for reuse, together with the version that released them. [Transactions](transactions.md) explains when a page may be reused.

## Rows and indexes

Every table and index has a number, and all its keys start with that number:

```text
table row    [table number][primary key values]              -> [other columns]
index entry  [index number][indexed values][primary key]     -> (empty)
```

`internal/tuple` encodes values so that comparing the bytes gives the same order as comparing the values:

| Type | Encoding after the type byte |
|---|---|
| `INT` | 8 bytes, big-endian, with the sign bit flipped so that negative numbers come first |
| `TEXT` | The bytes, with `00` written as `00 FF`, then `00 01` to end the text |
| `BOOL` | `00` or `01` |

`WHERE a = 1 AND b > 5` on a key `(a, b)` is therefore one continuous range of keys.

## Planner

The planner splits the `WHERE` condition at each `AND` and collects comparisons between a column and a constant. It gives each key two points for every leading column fixed with `=` and one point for a range on the next column. The highest score wins, and the primary key wins ties because an index needs a second lookup per row.

The full condition is still checked for every row found. A poor choice of plan can make a query slow, but cannot make it wrong.

If the chosen key already returns rows in `ORDER BY` order, forwards or backwards, there is no sort, and `LIMIT` stops the scan early.

The planner keeps no statistics. It cannot tell that an index matches most of the table, in which case a full scan would be faster.
