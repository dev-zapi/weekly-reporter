import { api, json } from '../lib/api.mjs'
import { requireArg, requireFlag } from '../lib/args.mjs'
import { fail, failResponse } from '../lib/errors.mjs'
import { emitJson, feedback, preview } from '../lib/output.mjs'
import { finalInput, hasFinalImpact, requireReportId, requireRevision, requireVariant } from '../lib/report-input.mjs'

function annotationScope({ flags, positional, entry }, detail = false) {
  const reportId = requireReportId(requireArg(positional, 0, 'report id', entry.usage))
  const variant = requireVariant(requireFlag(flags, 'variant', 'report variant', entry.usage))
  const collection = `/api/reports/${reportId}/variants/${variant}/annotations`
  if (!detail) return { path: collection, reportId, variant }

  const number = requireArg(positional, 1, 'annotation number', entry.usage)
  if (!/^A[1-9]\d*$/.test(number)) {
    fail('invalid annotation number', `got '${number}'`, 'use the number from wrp annotations list, such as A1')
  }
  return { path: `${collection}/${number}`, reportId, variant, number }
}

export async function list(args) {
  const { path } = annotationScope(args)
  const status = args.flags.status ?? 'open'
  if (status !== 'open' && status !== 'resolved') {
    fail('--status must be open or resolved', `got '${status}'`, 'pass --status open or --status resolved')
  }
  await readAnnotations(`${path}?status=${status}`, 'check the report and audience')
}

export async function show(args) {
  const { path } = annotationScope(args, true)
  await readAnnotations(path, 'check the report, audience and annotation number')
}

async function readAnnotations(path, fix) {
  const { status, body, bodyParsed } = await api(path)
  if (status !== 200) failResponse(status, body, fix)
  if (!bodyParsed) fail('annotation response unavailable', '', fix, { status })
  emitJson(body)
}

function annotationRevision({ flags, entry }) {
  return requireRevision(requireFlag(flags, 'expectedRevision', 'annotation revision', entry.usage), '--expected-revision', 1)
}

function targetAnchor({ flags, entry }) {
  const input = requireFlag(flags, 'anchor', 'anchor target', entry.usage)
  const fix = 'pass an anchor such as --anchor \'{"exact":"quoted text"}\''
  let target
  try {
    target = JSON.parse(input)
  } catch {
    fail('--anchor must be a JSON object', '', fix)
  }
  if (!target || typeof target !== 'object' || Array.isArray(target)) {
    fail('--anchor must be a JSON object', '', fix)
  }
  if ((target.blockIndex != null || target.blockId != null) &&
      (!Number.isSafeInteger(target.blockIndex) || target.blockIndex < 0 || typeof target.blockId !== 'string' || !target.blockId.trim())) {
    fail('block anchors require a blockIndex and blockId', '', 'use the index and id of the reviewed block')
  }
  return target
}

async function writeAnnotation(scope, suffix, method, payload, status, action, replyId) {
  const selection = scope.number ? `show ${scope.reportId} ${scope.number}` : `list ${scope.reportId}`
  const fix = `check the current state with wrp annotations ${selection} --variant ${scope.variant} before retrying`
  const response = await api(scope.path + suffix, json(method, payload), fix)
  if (response.status !== status) failResponse(response.status, response.body, fix)

  const receipt = response.body
  if (typeof receipt?.number !== 'string' || !Number.isSafeInteger(receipt.revision) || receipt.revision < 1 ||
      (scope.number && scope.number !== receipt.number)) {
    fail('annotation receipt unavailable', '', fix, { status: response.status, code: 'RECEIPT_UNAVAILABLE' })
  }
  const identifier = `#${scope.reportId} (${scope.variant}) ${receipt.number}`
  feedback(replyId ? 'annotation reply' : 'annotation', action, replyId ? `${identifier} reply ${replyId}` : identifier)
  emitJson(receipt)
}

export async function add(args) {
  const scope = annotationScope(args)
  const payload = {
    body: requireFlag(args.flags, 'body', 'annotation body', args.entry.usage),
    anchor: targetAnchor(args),
  }
  await writeAnnotation(scope, '', 'POST', payload, 201, 'added')
}

export async function reply(args) {
  const scope = annotationScope(args, true)
  const body = requireFlag(args.flags, 'body', 'reply body', args.entry.usage)
  await writeAnnotation(scope, '/replies', 'POST', { body }, 201, 'replied to')
}

async function changeStatus(args, path, action) {
  const scope = annotationScope(args, true)
  const expectedRevision = annotationRevision(args)
  await writeAnnotation(scope, path, 'POST', { expectedRevision }, 200, action)
}

export function resolve(args) {
  return changeStatus(args, '/resolve', 'resolved')
}

export function reopen(args) {
  return changeStatus(args, '/reopen', 'reopened')
}

export async function reanchor(args) {
  const scope = annotationScope(args, true)
  const payload = { expectedRevision: annotationRevision(args), anchor: targetAnchor(args) }
  if (args.flags.expectedFinalRevision != null) {
    payload.expectedFinalRevision = requireRevision(args.flags.expectedFinalRevision, '--expected-final-revision')
  }
  if (args.flags.resolve) payload.resolve = true
  if (args.flags.reply != null) payload.reply = requireFlag(args.flags, 'reply', 'reply body', args.entry.usage)
  await writeAnnotation(scope, '/re-anchor', 'POST', payload, 200, 're-anchored')
}

export function remove(args) {
  return deleteAnnotation(args, annotationScope(args, true))
}

export function deleteReply(args) {
  const scope = annotationScope(args, true)
  const replyId = requireArg(args.positional, 2, 'reply id', args.entry.usage)
  if (!/^[1-9]\d*$/.test(replyId)) {
    fail('invalid reply id', `got '${replyId}'`, 'use the id of the ordinary reply from wrp annotations show')
  }
  return deleteAnnotation(args, scope, replyId)
}

async function deleteAnnotation(args, scope, replyId) {
  if (args.flags.confirm) {
    const expectedRevision = annotationRevision(args)
    await writeAnnotation(scope, replyId ? `/replies/${replyId}` : '', 'DELETE', { expectedRevision }, 200, 'deleted', replyId)
    return
  }

  const fix = 'read the annotation and its thread with wrp annotations show'
  const response = await api(scope.path)
  if (response.status !== 200) failResponse(response.status, response.body, fix)
  const annotation = response.body
  if (annotation?.number !== scope.number || !Number.isSafeInteger(annotation.revision) ||
      annotation.revision < 1 || !Array.isArray(annotation.replies)) {
    fail('cannot preview deletion without the annotation and its revision', '', fix)
  }

  const identifier = `#${scope.reportId} (${scope.variant}) ${scope.number}`
  let target
  if (replyId) {
    const reply = annotation.replies.find((item) => String(item.id) === replyId)
    if (!reply) fail(`reply ${replyId} not found in ${identifier}`, '', fix)
    if (reply.kind !== 'reply') fail('System entries cannot be deleted individually', '', fix)
    target = `Delete reply ${replyId} on ${identifier}: ${JSON.stringify(reply.body)}`
  } else {
    target = `Delete annotation ${identifier} and ${annotation.replies.length} thread entries: ${JSON.stringify(annotation.body)}`
  }
  preview([
    target,
    `Annotation revision: ${annotation.revision}`,
    `Confirmation requires --confirm --expected-revision ${annotation.revision}`,
  ])
  process.exitCode = 1
}

export async function previewImpact(args) {
  const { path, reportId, variant } = annotationScope(args)
  const { status, body } = await api(path + '/preview-impact', json('POST', await finalInput(args.flags)))
  const fix = `read the current source and final with wrp reports show ${reportId} --variant ${variant}, then preview again`
  if (status !== 200) failResponse(status, body, fix)
  if (!hasFinalImpact(body)) fail('annotation impact preview unavailable', '', fix, { status, code: 'RECEIPT_UNAVAILABLE' })
  emitJson(body)
}
