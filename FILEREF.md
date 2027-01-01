# Placeholders (`.ref`)

A placeholder is a reference to a file, kept in another folder, for a purpose
similar to replicants in DEVONthink. It is a small text file and a third kind of
reference next to the Finder alias and the symlink. Placeholders are meant for
the Mac whose register holds the original, and not for transfer to another Mac.

An example is a financial model that also belongs to a project folder. The
placeholder goes into the project folder, and the model stays where it is worked
on. A double-click on the placeholder opens the model, also after the model was
renamed or moved.

Placeholders are made and opened by scripts in `quickaction/`. They are for
macOS. `register` itself has no command for them, and SPEC.md does not describe
them.

## Setup

The scripts are in this repository and not in the release bundle or the Homebrew
formula. They need an installed `register` and a checkout that stays where it is:

```sh
git clone https://github.com/rhsev/fileregister.git
cd fileregister
make install-services       # the Finder Quick Actions, restarts the Finder
make install-fileref-app    # opens placeholders on a double-click
```

The scripts need to know the notes folder. Put it into
`~/.config/fileregister/quickaction.env`:

```sh
GRUBBER_NOTES=$HOME/notes
```

[quickaction/README.md](quickaction/README.md) lists the other settings.

`make install-fileref-app` builds `Open Original.app` into `~/Applications`. The
app declares the type of `.ref` files and passes a placeholder to
`quickaction/fileref-open.sh`. When another program already opens `.ref` files,
choose the app in the Finder under Get Info, Open with. `make
uninstall-fileref-app` removes it.

Without the app, the script opens a placeholder from the shell:

```sh
quickaction/fileref-open.sh "Model North.xlsx.ref"
```

Any program that can run a script with the file as its argument can call it in
the same way.

## Format

A placeholder is a Markdown file with frontmatter. It is named after the original
with `.ref` appended, for example `Model North.xlsx.ref`.

```markdown
---
type: fileref
id: "482910337"
aka: "model-north:v2"
filename: "Model North.xlsx"
created: 2027-01-01
sha256: 0a97ba40e451e25ff961619a6529144ab438c01e1409f680e6aab20ce92868a5
---

Free text.
```

| Field | Meaning |
|---|---|
| `type` | Always `fileref`. Required. |
| `id` | The record id of the original. With an `id`, the id decides. |
| `aka` | A handle of the record. With an `id` it is a label for the reader. Without an `id`, the `aka` decides. |
| `filename` | The original's name when the placeholder was made. A hint. |
| `created` | The day the placeholder was made. A hint. |
| `sha256` | The original's content when the placeholder was made. Compared on request only. |

One of `id` and `aka` is required. Only the frontmatter is read, so the text
below it is free.

register reads only `yaml` blocks with `type: ref` as annotations. A placeholder
in the notes folder is therefore never taken for one.

A placeholder has no record of its own. Like any file it can be added to a
binder with `register add`, and then it is a member like any other.

## Fixed and moving placeholders

A placeholder with an `id` always opens the same file. Together with `sha256`
it documents one state of the original.

A placeholder with only an `aka` follows the handle. When the handle moves to
another record, the placeholder opens that record's file. This allows versions,
with a naming rule for handles. Each version is a file with a record of its own
and the handle `<name>:vN`. The newest one also has `<name>:latest`.

`register-version.sh` takes a file as the next version. It finds the highest
`<name>:vN`, gives the file the next number and moves `<name>:latest` to it:

```sh
quickaction/register-version.sh model-v1.xlsx model-north
quickaction/register-version.sh model-v2.xlsx model-north
quickaction/register-version.sh --list model-north
```

A placeholder with `aka: model-north:latest` and no `id` now opens
`model-v2.xlsx`.

Two rules apply when the keys disagree or one is missing:

- **`id` and `aka` name different records.** This happens when the handle on a
  fixed placeholder is moved to another record. The id decides, and the
  comparison reports the placeholder as `mismatch`.
- **No record has `<name>:latest`.** A moving placeholder then opens the
  highest `<name>:vN` whose file can be found (N from 1 to 99) and says so in a
  notification. The comparison reports it as `fallback`. When a record has
  `<name>:latest` and its file cannot be found, that is an error and no older
  version is opened.

## The scripts

| Script | Does |
|---|---|
| `register-quick-fileref.sh` | Makes a placeholder for each given file in a chosen folder. The Quick Action "Make Placeholder" calls it. |
| `fileref-open.sh` | Opens the original of each given placeholder. |
| `register-fileref-check.sh` | Compares the original with the `sha256` in the placeholder. |
| `register-version.sh` | Takes a file as the next version of a series, or lists a series. |
| `make-fileref-app.sh` | Builds `Open Original.app`. |
| `test-fileref.sh` | Runs the scripts against a register of its own (`make test-fileref`). |

**Making.** The Quick Action asks for the folder and shows a report at the end.
An original has to be a regular file (no folder, no package) and not a `.ref`
itself. Every file type is accepted. To allow only some types, list their
extensions in `~/.config/fileregister/fileref-types`, one per line. An original
without a record of its own is added to the register first, to no binder. An
existing file is never overwritten.

When the original has a handle, the script asks for the kind. "This version"
makes a fixed placeholder with `id`, `sha256` and, as a label, the first handle
that does not end in `:latest`. "Follow <handle>" makes a moving placeholder
with only that handle. It is named after the handle, because the original's name
changes with the version. `model-north:latest` gives
`model-north-latest.xlsx.ref`.

With `REGISTER_QA_DEST=<folder>` the script shows no dialogs and prints its
report. `REGISTER_QA_FOLLOW=<handle>` then makes moving placeholders.

**Opening.** `register resolve` turns the id or handle into the path the
original has now, and `open` hands it to its usual program. With
`FILEREF_HEADLESS=1` the script prints the path and opens nothing.

**Comparing.** The script takes placeholders, `--folder <dir>` or `--binder
<name>`. It prints one line per placeholder: `unchanged`, `changed`, `follows`
(a moving placeholder, nothing to compare), `fallback`, `mismatch`, `no sha256`,
`unreachable` or `invalid`. It writes nothing and exits with 1 unless every
placeholder is unchanged or follows.

## Limits

- After the original was deleted or its record forgotten, the placeholder opens
  nothing and reports that the original cannot be found. `register audit` does
  not know placeholders. `register-fileref-check.sh --folder` finds the dead
  ones.
- No command lists the placeholders of an original.
- A program that saves by replacing the file can drop its attributes and with
  them the id (see [FINDINGS-attributes.md](FINDINGS-attributes.md)). `register
  audit` reports such a file.
- Some programs use the extension `.ref` for formats of their own. The opener
  refuses a file without `type: fileref` in its frontmatter.
- Placeholders are not tested on a second Mac, on iOS or on Linux.
