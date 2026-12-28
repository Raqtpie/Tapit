import { useStore } from 'zustand'
import { useEffect, useState } from 'react'
import { Keyboard, Pressable, StyleSheet, Text, TextInput, View } from 'react-native'
import { useCopy } from '../i18n.ts'
import type { Client, Room } from '../data/client'
import { isGeneral } from '../data/projects'
import { waitLabel } from '../data/messageTime'
import {
  customLimit,
  invalidCustom,
  selectOption,
  validAnswer,
  type Answer,
  type QuestionForm,
} from '../data/questions'
import { utf8Length } from '../data/utf8'
import { Action, Icon, titleOf, u, usePalette } from './design'

function Choice({
  label, description, selected, multiple, disabled, onPress,
}: {
  label: string
  description?: string
  selected: boolean
  multiple: boolean
  disabled: boolean
  onPress: () => void
}) {
  const p = usePalette()
  return (
    <Pressable
      accessibilityRole={multiple ? 'checkbox' : 'radio'}
      accessibilityState={{ checked: selected, disabled }}
      accessibilityLabel={[label, description].filter(Boolean).join(' · ')}
      disabled={disabled}
      onPress={onPress}
      style={({ pressed }) => [
        styles.option,
        {
          backgroundColor: selected ? p.surface : p.code,
          borderColor: selected ? p.text : 'transparent',
        },
        pressed && u.press,
      ]}
    >
      <View style={[u.fill, { gap: 3 }]}>
        <Text style={{ color: p.text, fontSize: 13.5, lineHeight: 20 }}>{label}</Text>
        {!!description && <Text style={[u.small, { color: p.sub }]}>{description}</Text>}
      </View>
      <View
        style={[
          styles.pick,
          {
            borderRadius: multiple ? 5 : 9,
            borderColor: selected ? p.text : p.borderStrong,
            backgroundColor: selected ? p.text : 'transparent',
          },
        ]}
      >
        {selected && <Icon icon="check" color={p.surface} size={13} />}
      </View>
    </Pressable>
  )
}

function WaitTime({ since }: { since: number }) {
  useCopy()
  const p = usePalette()
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [])
  // The host sends no deadline. This is elapsed time since first seen on this phone.
  return (
    <Text style={{ color: p.warn, fontSize: 11, fontWeight: '500', fontVariant: ['tabular-nums'] }}>
      {waitLabel(since, now)}
    </Text>
  )
}

export function QuestionCard({ c, r, form, exclude }: {
  c: Client
  r: Room
  form: QuestionForm
  exclude: () => void
}) {
  const t = useCopy()
  const p = usePalette()
  const { answerItem, moveQuestion } = useStore(c.store, (s) => s.actions)
  const currentForm = useStore(c.store, (s) => s.form)
  if (currentForm?.form !== form) return null
  const { index, answers } = currentForm
  const { questions } = form
  const q = questions[index]
  const a = answers[index]
  const enabled = c.canAnswer(r, form)
  const last = index === questions.length - 1
  const count = utf8Length(a.custom ?? '')
  const step = (next: number) => {
    if (!c.canAnswer(r, form) || form.index !== index) return
    Keyboard.dismiss()
    moveQuestion(r, form, index, next)
  }
  const update = (answer: Answer) => {
    if (!c.canAnswer(r, form) || form.index !== index) return
    answerItem(r, form, index, answer)
  }
  const choose = (option: number | 'custom') => {
    if (!c.canAnswer(r, form) || form.index !== index) return
    const next = selectOption(q, form.answers[index], option)
    if (next.custom === undefined) Keyboard.dismiss()
    update(next)
  }
  const labels = [
    questions.length > 1 && t('question.progress', { index: index + 1, count: questions.length }),
    q.header,
    q.multiple && t('question.multiple'),
  ].filter(Boolean).join(' · ')
  return (
    <View style={[styles.card, { backgroundColor: p.surface, borderColor: p.border }]}>
      <View style={[u.line, { gap: 6, alignItems: 'flex-start' }]}>
        <Icon icon="laptop" size={14} color={p.sub} />
        <Text style={[u.small, u.fill, { color: p.sub }]}>
          {[c.current?.name, titleOf(r.agent), !isGeneral(r.project) && c.projectName(r)]
            .filter(Boolean).join(' · ')}
        </Text>
      </View>
      {!!labels && <Text style={[u.small, { color: p.sub }]}>{labels}</Text>}
      <View style={[u.line, { gap: 7 }]}>
        <Icon icon="shield" color={p.warn} size={16} />
        <Text accessibilityLiveRegion="polite" style={[u.fill, styles.title, { color: p.text }]}>
          {q.question}
        </Text>
        <WaitTime since={form.receivedAt} />
      </View>
      {q.options.map((option, i) => (
        <Choice
          key={i}
          label={option.label}
          description={option.description}
          selected={a.selected.includes(i)}
          multiple={q.multiple}
          disabled={!enabled}
          onPress={() => choose(i)}
        />
      ))}
      {q.allow_custom && !!q.options.length && (
        <Choice
          label={t('question.custom')}
          selected={a.custom !== undefined}
          multiple={q.multiple}
          disabled={!enabled}
          onPress={() => choose('custom')}
        />
      )}
      {a.custom !== undefined && (
        <TextInput
          key={q.id}
          multiline
          editable={enabled}
          value={a.custom}
          onTouchStart={exclude}
          onChangeText={(custom) => {
            const current = form.answers[index]
            if (current.custom !== undefined) update({ ...current, custom })
          }}
          accessibilityLabel={q.question}
          placeholder={t('question.placeholder')}
          placeholderTextColor={p.muted}
          style={[
            styles.input,
            { color: p.text, backgroundColor: p.code, borderColor: count > customLimit ? p.danger : p.border },
          ]}
        />
      )}
      {invalidCustom(q, a) && (
        <Text accessibilityLiveRegion="polite" style={[u.small, { color: p.danger }]}>
          {t('question.invalidCustom')}
        </Text>
      )}
      {count > customLimit && (
        <Text accessibilityLiveRegion="polite" style={[u.small, { color: p.danger }]}>
          {t('question.limit', { limit: customLimit, count })}
        </Text>
      )}
      <View style={u.line}>
        {index > 0 && (
          <Action
            text={t('question.previous')}
            kind="soft"
            disabled={!enabled}
            onPress={() => step(index - 1)}
            style={styles.action}
          />
        )}
        <Action
          text={
            r.action === 'question.answer'
              ? t('chat.submitting')
              : last
                ? t('question.confirm')
                : t('question.next')
          }
          disabled={!enabled || !validAnswer(q, a)}
          onPress={() => {
            if (form.index !== index || !validAnswer(q, form.answers[index])) return
            if (!last) step(index + 1)
            else {
              Keyboard.dismiss()
              void c.answer(r, form)
            }
          }}
          style={{ ...styles.action, flex: index > 0 ? 1.5 : 1 }}
        />
      </View>
    </View>
  )
}

export function QuestionReceipt({ text }: { text: string }) {
  const p = usePalette()
  return (
    <View style={[styles.result, { borderColor: p.border, backgroundColor: p.surface }]}>
      <Icon icon="check" color={p.live} size={16} />
      <Text accessibilityLiveRegion="polite" style={[u.note, { color: p.sub, flexShrink: 1 }]}>
        {text}
      </Text>
    </View>
  )
}

const styles = StyleSheet.create({
  card: { marginVertical: 10, padding: 14, borderRadius: 18, borderWidth: 1, gap: 10 },
  title: { fontSize: 14, lineHeight: 21, fontWeight: '600' },
  option: { ...u.line, borderWidth: 1, paddingVertical: 10, paddingHorizontal: 12, borderRadius: 11 },
  pick: { ...u.center, width: 18, height: 18, borderWidth: 1 },
  input: {
    ...u.font, minHeight: 48, maxHeight: 112, paddingHorizontal: 12, paddingVertical: 10,
    borderRadius: 11, borderWidth: 1, textAlignVertical: 'top',
  },
  action: { flex: 1, minHeight: 38, paddingVertical: 6, borderRadius: 11 },
  result: {
    ...u.line, alignSelf: 'flex-start', gap: 7, paddingVertical: 9,
    paddingHorizontal: 12, borderWidth: 1, borderRadius: 12,
  },
})
