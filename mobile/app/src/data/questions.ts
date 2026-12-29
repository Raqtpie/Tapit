import { utf8Length } from './utf8.ts'

export type QuestionRef = {
  question_id: string
  session_id: string
  instance_id: string
  turn_id: string
  call_id: string
}
export type Question = {
  id: string
  header?: string
  question: string
  multiple: boolean
  allow_custom: boolean
  options: { label: string; description?: string }[]
}
export type QuestionRequest = QuestionRef & { questions: Question[] }
export type Answer = { id: string; selected: number[]; custom?: string }
export type QuestionForm = QuestionRequest & {
  key: string
  receivedAt: number
  index: number
  answers: Answer[]
}
export const customLimit = 2000

const nonempty = (value: unknown): value is string =>
  typeof value === 'string' && value.trim().length > 0

export function questionRef(q: QuestionRef): QuestionRef {
  const { question_id, session_id, instance_id, turn_id, call_id } = q
  return { question_id, session_id, instance_id, turn_id, call_id }
}

export function parseQuestion(raw: unknown, session: string): QuestionRequest | undefined {
  if (!raw || typeof raw !== 'object') return
  const input = raw as QuestionRequest
  const ref = questionRef(input)
  if (
    ref.session_id !== session || ref.turn_id === 'idle' ||
    !Object.values(ref).every(nonempty) || !Array.isArray(input.questions) || !input.questions.length
  ) return
  const questions: Question[] = []
  const seen = new Set<string>()
  for (const item of input.questions) {
    if (
      !item || !nonempty(item.id) || seen.has(item.id) || !nonempty(item.question) ||
      (item.header !== undefined && typeof item.header !== 'string') ||
      (item.multiple !== undefined && typeof item.multiple !== 'boolean') ||
      (item.allow_custom !== undefined && typeof item.allow_custom !== 'boolean')
    ) return
    seen.add(item.id)
    const options = item.options ?? (item.allow_custom ? [] : undefined)
    if (!Array.isArray(options) || (!options.length && !item.allow_custom)) return
    if (options.some((o) => !o || !nonempty(o.label) ||
      (o.description !== undefined && typeof o.description !== 'string'))) return
    // Copy in a stable order. An index is meaningful only for this exact list of options.
    questions.push({
      id: item.id, ...(item.header && { header: item.header }), question: item.question,
      multiple: item.multiple === true, allow_custom: item.allow_custom === true,
      options: options.map(({ label, description }) => ({ label, ...(description && { description }) })),
    })
  }
  return { ...ref, questions }
}

export function questionKey(roomKey: string, q: QuestionRef) {
  return JSON.stringify([roomKey, questionRef(q)])
}

// Keep in-progress input in this room only. A reconnect must first retrieve the
// same request, including the questions and option order, before restoring it.
export function questionForm(
  roomKey: string,
  q: QuestionRequest,
  previous?: QuestionForm,
  agent?: string,
): QuestionForm {
  const key = questionKey(roomKey, q)
  const sameItems = previous && JSON.stringify(previous.questions) === JSON.stringify(q.questions)
  if (previous && sameItems && previous.key === key) return previous
  // A live CC AskUserQuestion callback can keep its draft ID through a
  // listener restart. Copy only unsent input into the newly issued form.
  // A tap on the old instance must still fail the client's identity check.
  if (
    previous && sameItems && agent === 'cc' &&
    /^ccq-[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/.test(q.question_id) &&
    previous.instance_id !== q.instance_id &&
    previous.key === questionKey(roomKey, { ...q, instance_id: previous.instance_id })
  ) {
    return {
      ...q, key, index: previous.index, receivedAt: previous.receivedAt,
      answers: previous.answers.map((a) => ({ ...a, selected: [...a.selected] })),
    }
  }
  return {
    ...q, key, index: 0, receivedAt: Date.now(),
    answers: q.questions.map(({ id, options, multiple }) => ({
      id,
      selected: q.questions.length === 1 && options.length && !multiple ? [0] : [],
      ...(!options.length && { custom: '' }),
    })),
  }
}

// An empty custom string means that the field is open but still unanswered.
// Undefined means the user has not chosen the custom option.
export function selectOption(q: Question, answer: Answer, index: number | 'custom'): Answer {
  if (index === 'custom') {
    if (!q.allow_custom) return answer
    if (answer.custom !== undefined && q.options.length && q.multiple)
      return { id: q.id, selected: answer.selected }
    return { id: q.id, selected: q.multiple ? answer.selected : [], custom: answer.custom ?? '' }
  }
  if (!Number.isInteger(index) || index < 0 || index >= q.options.length) return answer
  if (!q.multiple) return { id: q.id, selected: [index] }
  const selected = answer.selected.includes(index)
    ? answer.selected.filter((i) => i !== index)
    : [...answer.selected, index].sort((a, b) => a - b)
  return { ...answer, selected }
}

export function invalidCustom(q: Question, a: Answer) {
  const value = a.custom?.trim()
  if (!value) return false
  return /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f\u202a-\u202e\u2066-\u2069]/u.test(value) ||
    a.selected.some((i) => q.options[i]?.label.trim() === value)
}

export function validAnswer(q: Question, a: Answer) {
  if (a.id !== q.id || !Array.isArray(a.selected)) return false
  const hasCustom = a.custom !== undefined
  if (hasCustom && (!q.allow_custom || !nonempty(a.custom) || invalidCustom(q, a) || utf8Length(a.custom) > customLimit))
    return false
  const count = a.selected.length + Number(hasCustom)
  return count > 0 && (q.multiple || count === 1) &&
    new Set(a.selected).size === a.selected.length &&
    a.selected.every((i) => Number.isInteger(i) && i >= 0 && i < q.options.length)
}

export function answerBody(form: QuestionForm) {
  if (!form.questions.length || form.questions.length !== form.answers.length) return
  const answers: Answer[] = []
  for (const [index, q] of form.questions.entries()) {
    const a = form.answers[index]
    if (!a || !validAnswer(q, a)) return
    answers.push({
      id: q.id, selected: [...a.selected],
      ...(a.custom !== undefined && { custom: a.custom.trim() }),
    })
  }
  return { ...questionRef(form), answers }
}

// Only a successfully acknowledged form becomes a local receipt. Never
// infer which question a user answered from adjacent assistant messages.
export function questionReply(form: QuestionForm): import('./session.ts').Entry {
  const replies = form.questions.map(({ question, options }, index) => {
    const { selected, custom } = form.answers[index]
    const values = selected.map(i => options[i].label)
    if (custom?.trim()) values.push(custom.trim())
    return { question, answer: values.join(' · ') }
  })
  return { step: -2, role: 'user', sent_at_ms: Date.now(), replies,
    text: replies.map(r => r.question + '\n' + r.answer).join('\n\n') }
}

export function answeredInHistory(history: import('./session.ts').Entry[], reply: import('./session.ts').Entry) {
  return history.some(row => row.role === 'user' && !!row.replies?.length && row.text === reply.text &&
    row.replies.length === reply.replies?.length &&
    row.replies.every((pair, i) => pair.question === reply.replies?.[i].question && pair.answer === reply.replies[i].answer))
}
