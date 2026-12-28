# Testing

```console
$ make test    # all tests
$ make check   # formatting, vet and all tests with the race detector
$ make fuzz    # each fuzz test for 20 seconds
$ make bench   # benchmarks
```

CI runs `make check` on Linux and macOS.

## What is checked, and how

| Guarantee | Method | Test |
|---|---|---|
| The tree behaves like a sorted map | Random operations, compared with a Go map | [`btree/tree_test.go`](../internal/btree/tree_test.go) |
| The tree keeps its structure and leaks no pages | A checker that walks the whole tree | [`btree/check.go`](../internal/btree/check.go) |
| A crash never loses a commit or exposes half of one | Simulated crash after every file operation | [`pager/crash_test.go`](../internal/pager/crash_test.go) |
| A failed write or sync is not hidden | Injected errors at each step of a commit | [`pager/crash_test.go`](../internal/pager/crash_test.go) |
| Every page has exactly one owner | A checker for the whole file, also available as `hazinadb -check FILE` | [`pager/check.go`](../internal/pager/check.go) |
| Every index matches its table | A checker for rows and indexes, also part of `hazinadb -check FILE` | [`table/verify.go`](../internal/table/verify.go) |
| Transactions are serializable | One case per kind of conflict, and concurrent counters | [`kv/kv_test.go`](../internal/kv/kv_test.go) |
| Encoded values sort correctly | Every pair from a list of edge cases | [`tuple/tuple_test.go`](../internal/tuple/tuple_test.go) |
| Indexes never change a result | Random queries with and without indexes | [`sql/exec_test.go`](../internal/sql/exec_test.go) |
| Damaged or hostile input gives an error | Fuzz tests | `Fuzz*` in `btree`, `tuple`, `table` and `sql` |

## The crash test

The test runs 25 commits through a file that records each write, resize and sync. It then goes through the recording and, for each position, builds the file as a crash at that moment could have left it:

- Everything before the last sync is present.
- Each operation after it is kept, lost, or cut short, at random.

It opens each of these files, runs the full check, and compares every key with what the recovered commit should contain. The recovered commit must be the last one that returned, or the one in progress. Four rounds with different random choices run in parallel.

The simulation assumes that a successful `fsync` is honest and that a torn write keeps a prefix of the data. It does not cover disks that lie about syncing.
