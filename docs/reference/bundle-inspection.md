# Bundle inspection output

Kind: reference

`prifly bundle inspect --json <bundle-dir>` prints one `BundleInspection/v2` object: one line of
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
| `schema` | Always `BundleInspection/v2`. |
| `result` | `ok` when there are no diagnostics, else `invalid`. |
| `effect` | Always `none`: nothing was staged or started. |
| `manifest_sha256` | Lowercase hex SHA-256 of the exact bytes of `bundle.json`. Present only when `result` is `ok`. |
| `complete` | `false` when one of four limits cut the inspection or a list short. See [What complete means](#what-complete-means). |
| `diagnostics` | Always an array, empty when `result` is `ok`: the text form's diagnostic lines, in the same order. |
| `notices` | Always an array: what is reported and not refused, in the same order as the text form's lines that start with `notice:`. A notice changes neither `result` nor the exit code. |

Each diagnostic and each notice has three strings:

| Field | Meaning |
|---|---|
| `path` | Where the finding is: a JSON path into `bundle.json`, which continues into an artifact's content after `$.artifacts[n].content`. `$` alone names no place inside it. It can be cut: see [Cut text](#cut-text). |
| `code` | What kind of finding it is. New codes can appear within v2, so treat an unknown code as a finding. |
| `detail` | An explanation for a person. Its wording can change within v2. |

Decide on `code` and `path`, not on `detail`.

## What complete means

`false` means that one of these four limits cut the inspection or a list short, so there may be
findings or notices that the lists do not hold:

- the number of diagnostics, or of notices, which are counted apart;
- the work spent on repeated keys and malformed strings in `bundle.json`;
- the total number of bytes read from artifact files;
- the number of JSON values in the bundle, when an artifact's content takes it past the limit.

A list of notices that was cut ends with the code `incomplete-notices`, which says nothing about
diagnostics. For every other cause the last diagnostic has the code `incomplete-diagnostics`. Both
entries have the path `$`.

`true` means only that none of those four did so, not that every fault is listed. A finding can
end the inspection or skip later checks, and nothing else in the object says so. An unsupported
manifest schema ends it, and so does a `bundle.json` that is missing, too large, nested too deeply or
holds too many values by itself. An artifact file that is missing or too large by itself is not
checked further. Correcting the listed findings may therefore bring out others, whatever `complete`
says.

## Paths

A Work Item's `implementation_envelope` lists files and folders in the repository, relative to its top.
One that is empty, absolute, the top itself, or has a `..`, `.`, `//` or `\` in it is `invalid-path`.

## Predicted sizes

These checks run once a Review Package in the bundle proposes `EXECUTION`, with or without a release
([PF-PLAN-11](../explanation/delivery-planning.md#the-change-size-limit)). When several such packages
state limits, the lowest counts.

| Code | Meaning |
|---|---|
| `missing-size-limit` | Such a package states no `change_size_limit`. |
| `too-large` | A figure is over 1,000,000: its limit in net lines, the upper end of an item's net lines, or the attempts or Worker minutes of an envelope. No corrected size is compared when the lowest limit is, and no total of a forecast when one of the others is. |
| `missing-size` | A Work Item states no `predicted_size`. |
| `missing-size-basis` | Its size names neither the code read nor another Work Item that will create it. Naming only the item itself counts as naming none. Two items that name only each other are not refused. |
| `missing-correction` | Such a package names no `correction`. |
| `different-correction` | Two such packages name different corrections. The first one's is used. |
| `oversized-work-item` | The upper end of its net lines or files is over the limit, or its expected net lines are once corrected by earlier results of the same basis. A middle ratio of one or less changes nothing. It names no `exception` and is not marked `to_divide`. |
| `needless-mark` | An item marked `to_divide` is within the limit by both figures. |
| `unsupported-mark` | A marked item waits for one that its size does not rest on as code still to be written, or for itself. Two marked items that wait for each other are not refused, though neither could ever be divided. |
| `missing-split-rule` | An item is marked and such a package states no `split_rule`. |
| `missing-forecast` | A package states no `forecast`, though an earlier result says how many attempts a pull request takes. |
| `no-forecast` | A notice: results are listed and none says so, so no attempts can be forecast. A forecast of the rest can still be stated, and is then checked. |
| `wrong-forecast` | A figure of the forecast, or the `pull_requests` of a mark, is not what the Work Items give once corrected. Totals are not compared while an item, its size or its envelope is not known, or is `too-large`. |
| `forecast-over-envelope` | A notice: the forecast takes more attempts or minutes than the items' envelopes hold. The owner's question has to say so; whether it does is not checked here. |
| `provisional-sizes` | A notice: how many items have a size that is not corrected, because fewer than three earlier results are of its basis. Sizes below 50 lines are not counted: they are never corrected. Whether results are missing from the list is for the review to judge. |
| `size-exception` | A notice: the Work Item gives a reason to be over the limit. It still needs a size and a basis. Whether the owner released the exception is not checked here. |

The basis used is the weakest that applies: `ASSUMED` when planned items still have to write code
that the item builds on, when no code is named, or when no basis is claimed; `TRIAL` only for a draft that lacks nothing;
else `READ`. Whether the proof shows what is claimed, and whether a planned item has really not
written its code yet, is not checked here.

A Work Item whose pull request changes only documentation is held to the same checks, because the
bundle does not say which items those are. Such a change is planned and reviewed by section, not by
this limit. The item still needs a size and a basis. When it is over the limit, its author gives that
reason as the `exception`, and the item is reported and not refused.

## Earlier results

These checks run on every `EstimateCorrection/v1` file, whatever the package proposes.

| Code | Meaning |
|---|---|
| `wrong-ratio` | A ratio, or the number of results used, is not what the listed results give. Nothing is compared while a result cannot be read. |
| `duplicate-result` | An item is listed twice. |
| `too-large` | A count is over 1,000,000. |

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
