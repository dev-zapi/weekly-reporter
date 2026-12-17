import { readFile } from 'node:fs/promises'

import { fail } from './errors.mjs'

const VARIANTS = ['leadership', 'personal']

/**
 * A report id from a positional argument, or one error envelope. Strict digits:
 * a leading `#` is tolerated for callers holding the old list-line token, but
 * the retired script's `parseInt` tolerated suffixes such as `12abc`; wrp does
 * not.
 */
export function requireReportId(raw) {
  const token = String(raw ?? '').replace(/^#/, '')
  if (!/^\d+$/.test(token)) {
    fail('a numeric report id is required', `got '${raw ?? ''}'`, 'find the id with wrp reports list')
  }
  return Number(token)
}

export function requireVariant(raw) {
  if (!VARIANTS.includes(raw)) {
    fail(`--variant must be leadership or personal`, `got '${raw ?? ''}'`, 'pass --variant leadership or --variant personal')
  }
  return raw
}

/** Revisions travel as exact JSON numbers rather than truncated decimals. */
export function requireRevision(raw, flag, minimum = 0) {
  const revision = Number(raw)
  if (!/^\d+$/.test(raw) || !Number.isSafeInteger(revision) || revision < minimum) {
    fail(`${flag} must be an integer of at least ${minimum}`, `got '${raw}'`, 'read the current revision with the relevant show command')
  }
  return revision
}

export async function finalInput(flags) {
  if ((flags.content == null) === (flags.file == null)) {
    fail(
      'provide exactly one of --content or --file',
      flags.content == null ? 'neither was given' : 'both were given',
      'final bodies are multi-line markdown — --file is the reliable path',
    )
  }

  let content = flags.content
  if (flags.file != null) {
    try {
      content = await readFile(flags.file, 'utf8')
    } catch (error) {
      fail('cannot read --file', `${flags.file}: ${error.message}`, 'check the path, then retry')
    }
  }
  if (!content || !content.trim()) {
    fail('final content cannot be empty', '', 'write the final first, then pass it with --file')
  }

  const input = { content }
  if (flags.sourceRevision != null) {
    input.sourceRevision = requireRevision(flags.sourceRevision, '--source-revision')
  }
  if (flags.expectedFinalRevision != null) {
    input.expectedFinalRevision = requireRevision(flags.expectedFinalRevision, '--expected-final-revision')
  }
  return input
}

export function hasFinalImpact(body) {
  return Number.isSafeInteger(body?.finalRevision) && body.finalRevision >= 0 &&
    Array.isArray(body.annotationImpact?.review) && Array.isArray(body.annotationImpact?.recovered)
}
