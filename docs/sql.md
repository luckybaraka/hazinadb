# SQL reference

Keywords and unquoted names are not case-sensitive. Names in double quotes keep their case and may contain any character. Text is written in single quotes, and `''` stands for one quote. Comments start with `--`.

## Types

| Type | Also accepted | Go type in results |
|---|---|---|
| `INT` | `INTEGER`, `BIGINT` | `int64` |
| `TEXT` | `VARCHAR` | `string` |
| `BOOL` | `BOOLEAN` | `bool` |

There is no `NULL`. Every column needs a value.

## Statements

```sql
CREATE TABLE name (column type, ..., PRIMARY KEY (column, ...))
CREATE TABLE name (column type PRIMARY KEY, column type, ...)
DROP TABLE name

CREATE INDEX name ON table (column, ...)
DROP INDEX name ON table

INSERT INTO table [(column, ...)] VALUES (expression, ...), ...
UPDATE table SET column = expression, ... [WHERE condition]
DELETE FROM table [WHERE condition]

[EXPLAIN] SELECT * | expression [AS name], ... FROM table
    [WHERE condition]
    [ORDER BY column [ASC | DESC], ...]
    [LIMIT expression] [OFFSET expression]

BEGIN
COMMIT
ROLLBACK
```

`BEGIN`, `COMMIT` and `ROLLBACK` work in the shell and in a `Session`. Go code normally uses `DB.Update` and `DB.View`.

## Expressions

From loosest to tightest:

| Operators | Operands |
|---|---|
| `OR` | `BOOL` |
| `AND` | `BOOL` |
| `NOT` | `BOOL` |
| `=` `!=` `<>` `<` `<=` `>` `>=` | Two values of the same type |
| `+` `-` | `INT` |
| `*` `/` `%` | `INT` |
| `-` (sign) | `INT` |

Integer overflow and division by zero are errors. Text is compared byte by byte.

## Parameters

Use `?` for values that come from outside the program. They are never parsed as SQL, so they cannot change the meaning of a query:

```go
db.Exec("SELECT * FROM users WHERE name = ?", name)
```

Parameters may be `int`, `int32`, `int64`, `string` or `bool`. Their number must match the number of placeholders.

## Limits

| Limit | Value |
|---|---|
| Query text | 1 MiB |
| Nesting of expressions | 200 levels |
| Binary operators in one statement | 10,000 |
| Primary key, encoded | 1,000 bytes |
| Index entry including the primary key, encoded | 1,000 bytes |
| Other columns of a row, encoded | 3,000 bytes |
