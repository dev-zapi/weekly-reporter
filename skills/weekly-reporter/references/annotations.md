# annotations — weekly report annotations (周报批注)

Every command takes a report ID and an explicit `--variant leadership|personal`.
The audiences have separate threads and independent annotation numbers. Use the
display number, such as `A1`, for a thread and the numeric `replies[].id` for a
reply. Annotations on a stale final remain available.

## Read a thread or preview a candidate final

```bash
wrp annotations list 31 --variant leadership [--status open|resolved]
wrp annotations show 31 A2 --variant leadership
wrp annotations preview-impact 31 --variant leadership --file candidate.md \
  [--source-revision 5] [--expected-final-revision 8]
```

Each read returns one compact line of API JSON. `list` returns an array and
defaults to `open`. `show` returns one annotation with its anchor, current
resolution, status, revision, author, and thread. Thread entries have a `kind`.
Ordinary replies have `kind: "reply"`.

`preview-impact` computes the effects of a candidate Markdown final without
saving. Give exactly one of `--file` and `--content`. Pass the source and final
revisions you read from `wrp reports show` to check both preconditions. The
response contains the current `finalRevision` and `annotationImpact` with two
arrays.

- `review` contains new or changed manual review items, such as lost anchors or
  changed candidate locations.
- `recovered` contains anchors that moved or were automatically found again.

Each item includes the annotation number, revision, lifecycle status, original
anchor, and its `before` and `after` resolutions. Use the same candidate and
revisions for the actual save. Read the actual impact from the
[`reports save-final` receipt](reports.md#writing) before applying approved
annotation changes.

## Add and update

```bash
wrp annotations add 31 --variant leadership --body 'Clarify the release date.' \
  --anchor '{"exact":"**Pilot release**"}'
wrp annotations reply 31 A2 --variant leadership --body 'The pilot launched Friday.'
wrp annotations resolve 31 A2 --variant leadership --expected-revision 4
wrp annotations reopen 31 A2 --variant leadership --expected-revision 5
wrp annotations re-anchor 31 A2 --variant leadership --expected-revision 6 --expected-final-revision 9 \
  --anchor '{"exact":"Pilot release on Friday"}' [--resolve] [--reply 'Updated the date.']
```

Supply an anchor as a JSON object. Use a Markdown quote in `exact`, with
`prefix` and/or `suffix` when the quote repeats. To select a specific block,
supply its `blockIndex` and `blockId` together from the reviewed location
(`block.index` and `block.id`). To select part of that block, also pass
`start` and `end` as Unicode code point offsets into its normalized text. The
server validates the target against the current final. In Flow C, pass the
successful save receipt’s `finalRevision` as `--expected-final-revision`. If
the final changed, the server returns `409 FINAL_REVISION_CONFLICT` and the
anchor and any combined actions require renewed review.

Resolution, reopening, re-anchoring and deletion require the annotation's
reviewed `revision` as `--expected-revision`. A standalone reply appends
without a revision precondition. Re-anchoring may combine a change of anchor,
resolution and a reply in one write and advances the revision once. Success
stdout has one `✓` line followed by the unmodified JSON receipt. Read errors
from the JSON envelope on stderr. After a conflict, network failure, timeout, or
unavailable receipt, read the current thread before considering a retry.

## Delete an annotation or an ordinary reply

```bash
wrp annotations delete 31 A2 --variant leadership
wrp annotations delete-reply 31 A2 27 --variant leadership
```

The first run prints `PLAN:` with the target, scope and annotation revision,
then exits `1`. Deleting an annotation includes every thread entry and its
references. Deleting an ordinary reply removes that reply and its references.
System entries stay in the thread until the annotation is deleted.

Show the plan to the user. If approved, rerun the same command with
`--confirm --expected-revision <revision-from-plan>`. A `409 REVISION_CONFLICT`
requires a fresh preview and approval. Keep the successful JSON receipt.
