# Transactions

## Guarantees

| Property | How it is provided |
|---|---|
| Atomicity | A commit becomes visible through a single write to a meta slot |
| Isolation | Serializable: the result is the same as running the transactions one at a time |
| Durability | When commit returns, the data has been synced to disk |

## Commit

1. Write the new pages to unused places in the file.
2. `fsync`.
3. Write the new version to the meta slot that holds the older version.
4. `fsync`.

A crash before step 3 leaves the previous version in place, because nothing it uses was overwritten. A crash during step 3 damages at most one slot, and its checksum shows it, so the other slot is used. The first sync matters: without it, the disk could store the meta slot before the pages it points to.

If a write or sync fails, the pager refuses further commits until the file is reopened. After a failed `fsync` the operating system may have discarded the data and still report success the next time, so trying again is not safe. Reads continue to work.

## Snapshots

A transaction reads the version that was current when it began. Later commits write other pages, so readers need no locks.

This decides when a page can be reused. A page released by version 8 is still part of version 7. It is reused only when no open transaction reads version 7 or older. A transaction that stays open for a long time therefore makes the file grow.

## Conflicts

Writes stay in memory until commit. A writable transaction also records what it read: single keys, and whole ranges for scans. At commit:

1. Compare the recorded reads with the keys written by every commit since the transaction began.
2. If any overlap, fail with `ErrConflict` and write nothing.
3. Otherwise apply the writes to the current version and commit.

Consider two transactions that each read what the other one writes:

```text
A: reads x, writes y        B: reads y, writes x
A: commit                   succeeds
                            B: commit    ErrConflict, because A changed y
```

Snapshots alone would let both succeed, although no serial order gives that result. This is known as write skew.

Recording ranges catches phantoms, where another transaction inserts a row into a range that was already read. The range counts even if a scan stops early because of `LIMIT`. That can cause an unnecessary conflict, but never misses a real one.

`DB.Update` runs a conflicting transaction again, up to 50 times. Its function must therefore have no side effects outside the database.

Commits run one at a time. This scheme suits short transactions that seldom touch the same rows. With heavy contention on a few rows, much of the work is repeated.

## Errors inside a transaction

A failed `INSERT`, `UPDATE` or `DELETE` may have changed some rows in the write buffer already. The transaction is then aborted, and only a rollback is accepted. A failed `SELECT` changes nothing and does not abort it.
