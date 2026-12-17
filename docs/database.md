---
title: Database Panel
---
The **Database** panel opens a SQLite file, or a CSV or TSV file, from the channel's folders and shows what's inside: its tables, views, indexes and triggers, a table's rows, and a SQL console. It only reads. Other database engines may come later.

Related docs: [Layouts](layouts.md) | [Editor](editor.md) | [API](api.md#database)

---

## Opening a database

There are three ways in:

- **Files panel:** right-click a `.db`, `.sqlite`, `.sqlite3`, `.db3`, `.csv` or `.tsv` file and choose **Open in Database**.
- **Editor:** a SQLite file opens in the [Hex view](editor.md#binary-files), whose header has an **Open in Database** button. A CSV or TSV file opens as text, with the same button over its top right corner, or in its header when it's [too large to load whole](editor.md#large-files).
- **The panel's picker:** the file name at the top of the panel opens a list. It shows the databases opened recently in the channel, and searches the channel's folders for database files as you type.

Each way opens the Database pane, or focuses it if the layout already has one. The panel remembers the last 10 databases per channel and opens the most recent one when it mounts. A database that's no longer there is dropped from the list.

The file must lie in one of the channel's folders (its directory or an [extra directory](api.md#extra-directories)). The same path checks as for the file API apply: a path that leaves the folder, through `..` or a symlink, is refused.

## CSV and TSV files

A CSV or TSV file opens as a database with one table, named after the file without its extension, with any character other than a letter, a digit or `_` turned into `_`: `sales 2026.csv` becomes the table `sales_2026`, and `2026-q1.csv` becomes `t_2026_q1`. Everything else works as for a SQLite file: the table, its filter and sorting, the console and the exports.

- **Columns:** the first row names them. A blank name becomes `column 3` (its position), and a repeated name gets `_2`, `_3`. A row longer than the header adds columns; a shorter one leaves the rest `NULL`.
- **Separator:** a `.tsv` file is split on tabs. For a `.csv` file, the separator is whichever of `,` `;` tab and `|` the first line holds most, outside quotes.
- **Types:** a column whose values are all whole numbers is `INTEGER`; all numbers, `REAL`; anything else, `TEXT`. A number with a leading zero, such as `01234`, keeps the column `TEXT`, so codes and zip codes keep their zeros. An empty field is `NULL`.

The daemon loads the file into a SQLite database held in memory, and keeps it there for the next request. Each request checks the file's size and modification time first, and loads it again if either changed, so an agent's edits show up on **Refresh**. A copy is dropped after 5 minutes without a request, and when the daemon restarts. Copies together are kept under 256 MB of CSV: past that, the one asked for longest ago goes first. A file over 256 MB doesn't open.

## Schema

The left side lists the database's objects in groups: tables, views, indexes and triggers. Indexes and triggers start collapsed. Hovering an object shows its columns, with their types, primary key, `NOT NULL` and foreign keys; for an index or trigger, its table and its SQL. **Refresh** reads the schema again and reloads the open tables, for when an agent has changed the file.

## Tables

Clicking a table or view opens it in a tab, next to the **Console** tab. Each database reopens on the tabs it last had open, with the same one shown; tabs on tables that no longer exist close. A table tab shows its rows 500 at a time:

- **Sorting:** clicking a column header sorts on it, ascending, then descending, then not at all. The database sorts, so the order is the whole table's, not the page's.
- **Filtering:** the WHERE box takes a SQL condition, such as `status = 'open' AND id > 10`. It applies on Enter, and stays applied the next time the table opens. Clearing the box and pressing Enter removes it.
- **Paging:** the footer shows `1–500 of 12,340` and the previous and next buttons.
- **Export CSV** saves every matching row, sorted the same way, as `<table>.csv`.

## The grid

Tables and console results share one grid:

- Columns can be resized by dragging the edge of their header.
- `NULL` shows dimmed, and a blob as its size (`BLOB 2.1 KB`).
- Clicking a cell selects it; the arrow keys move the selection, and Cmd/Ctrl+C copies its value.
- Double-clicking a cell, or pressing Enter, shows its whole value. JSON is shown indented.

Very long values are cut short on the way to the app: a text over 16 KB arrives shortened, and a blob as its size and its first 64 bytes. An integer beyond what a JavaScript number holds exactly arrives as text, so it shows every digit.

## Console

The **Console** tab is a SQL editor that completes keywords and the database's table and column names.

- **Cmd/Ctrl+Enter** (or **Run**) runs the selected text, or else the statement under the cursor, so a console can hold several statements separated by `;`.
- The status line shows how many rows came back and how long the statement took.
- A statement returns its first 500 rows. **Load more** fetches 500 more, up to 5,000.
- **Export CSV** saves the statement's full result as `query.csv`, with no row limit.
- **↑ / ↓** in an empty console step through the last 50 statements run on that database.

The console's text and its history are kept per database (a CSV file counts as one), as are the open tabs and each table's filter, in the app's local storage.

## Read-only

The panel opens a database read-only, and SQLite refuses any statement that would write, including `ATTACH` and `VACUUM INTO`. A refused statement shows "the Database panel only reads". Writes the agent makes in the meantime show up on **Refresh**.

Every request, a page, a statement or an export, stops after 30 seconds.

## API

The panel talks to four routes, open to the app's owner token only, not to agents: [`db/schema`, `db/rows`, `db/query` and `db/export`](api.md#database).
