# File format

This describes format version 1. The file is a sequence of 4096-byte pages, and a page number is its offset divided by 4096. Integers are little-endian unless noted.

| Page | Content |
|---|---|
| 0, 1 | Meta slots |
| 2 and up | Tree nodes, free list pages and free pages, in any order |

## Meta slot

Version `v` is written to slot `v % 2`. The slot with a valid checksum and the highest version describes the current state.

| Offset | Size | Field |
|---|---|---|
| 0 | 8 | `HAZINADB` |
| 8 | 4 | Format version, 1 |
| 12 | 4 | Page size, 4096 |
| 16 | 8 | Version, one higher with each commit |
| 24 | 8 | Root page of the tree, 0 if the tree is empty |
| 32 | 8 | Number of pages in use by the file |
| 40 | 8 | Free list: page at the head |
| 48 | 8 | Free list: sequence number at the head |
| 56 | 8 | Free list: page at the tail |
| 64 | 8 | Free list: sequence number at the tail |
| 72 | 8 | Reserved, zero |
| 80 | 4 | CRC-32C of bytes 0 to 79 |

## Tree node

| Offset | Size | Field |
|---|---|---|
| 0 | 2 | Type: 1 internal, 2 leaf |
| 2 | 2 | Number of cells, `n` |
| 4 | 4 | CRC-32C of the page without this field |
| 8 | 2 × n | End of each cell, relative to the start of the cell area |
| 8 + 2n | | Cells |

| Node | Cell |
|---|---|
| Leaf | Key length (2 bytes), key, value |
| Internal | Child page (8 bytes), first key below that child |

A key has 1 to 1000 bytes and a value in the tree at most 3072, so one pair of maximum size always fits in a page. The key-value layer lowers the value limit to 3000, which leaves room for a marker byte in its write buffer.

## Free list page

| Offset | Size | Field |
|---|---|---|
| 0 | 2 | Type: 3 |
| 8 | 8 | Next page of the list, 0 in the last one |
| 16 | 204 × 20 | Entries: page number (8), version that released it (8), CRC-32C (4) |

The list is a queue. Sequence number `s` is in entry `s % 204` of its page. New entries go to the tail and pages are taken from the head.

The tail page is the only page changed in place. A torn write would break a checksum over the whole page, so each entry has its own, computed over the sequence number, the page number and the version. A commit adds entries only after the tail position stored in the previous meta slot, and rewrites the earlier ones with the same bytes.

## Keys

Every key starts with a 4-byte big-endian number that says what it belongs to.

| Number | Key | Value |
|---|---|---|
| 1 | (nothing more) | Next unused number, 4 bytes big-endian |
| 2 | Table name | Table definition |
| 100 and up, table | Primary key values | Other columns, in table order |
| 100 and up, index | Indexed values, then primary key values | Empty |

[Architecture](architecture.md#rows-and-indexes) describes how values are encoded.

## Damaged and untrusted files

Checksums catch accidental damage. They are not signatures, so they cannot reveal a file that someone built on purpose to mislead. Sizes, page numbers and tree depth are checked while reading, and `hazinadb -check FILE` verifies the whole file. Run it before using a file from an unknown source.

The file is memory-mapped. If another program makes it shorter while it is open, the operating system stops the process. New files can be read and written only by their owner, which prevents this unless the permissions are changed.
