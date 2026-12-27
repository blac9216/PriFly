# Bundle inspection output

Kind: reference

`prifly bundle inspect --json <bundle-dir>` prints one `BundleInspection/v1` object: one line of
printable ASCII, then a newline. It reports the same findings as the text form, with the same exit
codes. It is the inspection part of the versioned JSON output that
[Operator experience](../explanation/operator-experience.md#initial-supported-control-surface)
asks for.

The command stages and starts nothing, so the object is no record of an import, a review or a
release.

| Exit code | Meaning |
|---|---|
| 0 | No diagnostics. |
| 1 | At least one diagnostic. |
| 2 | Usage error: the message goes to standard error and no object is printed. |

## Fields

| Field | Meaning |
|---|---|
| `schema` | Always `BundleInspection/v1`. |
| `result` | `ok` when there are no diagnostics, else `invalid`. |
| `effect` | Always `none`: nothing was staged or started. |
| `manifest_sha256` | Lowercase hex SHA-256 of the exact bytes of `bundle.json`. Present only when `result` is `ok`. |
| `complete` | `false` when one of four limits cut the inspection or its list short. See [What complete means](#what-complete-means). |
| `diagnostics` | Always an array, empty when `result` is `ok`: the text form's diagnostic lines, in the same order. |

Each diagnostic has three strings:

| Field | Meaning |
|---|---|
| `path` | Where the finding is: a JSON path into `bundle.json`, which continues into an artifact's content after `$.artifacts[n].content`. `$` alone names no place inside it. It can be cut: see [Cut text](#cut-text). |
| `code` | What kind of finding it is. New codes can appear within v1, so treat an unknown code as a finding. |
| `detail` | An explanation for a person. Its wording can change within v1. |

Decide on `code` and `path`, not on `detail`.

## What complete means

`false` means that one of these four limits cut the inspection or its list short, so there may be
findings that the list does not hold:

- the number of diagnostics;
- the work spent on repeated keys and malformed strings in `bundle.json`;
- the total number of bytes read from artifact files;
- the number of JSON values in the bundle, when an artifact's content takes it past the limit.

The last diagnostic then has the code `incomplete-diagnostics` and the path `$`.

`true` means only that none of those four did so, not that every fault is listed. A finding can
end the inspection or skip later checks, and nothing else in the object says so. An unsupported
manifest schema ends it, and so does a `bundle.json` that is missing, too large, nested too deeply or
holds too many values by itself. An artifact file that is missing or too large by itself is not
checked further. Correcting the listed findings may therefore bring out others, whatever `complete`
says.

## Cut text

A key, a path, a detail or a value shown in a detail is cut when it is too long, and marked
`...(shortened)`. A path is cut when the mark stands directly after a key (after the closing quote of
a quoted one) or at the end of the path. The same characters inside a key's closed quotes are the
bundle's own text.

A cut path does not name an exact place. Two findings at different places can then have the same
`path`, `code` and `detail`, so do not merge entries that look alike.

## Versions

Adding, removing or renaming a field, or changing what one means, needs a new version. A new code, a
new wording of `detail`, or a different limit or cut length, does not. The cut lengths and the limits
on diagnostics, bytes and values are constants in `internal/bundle`.
