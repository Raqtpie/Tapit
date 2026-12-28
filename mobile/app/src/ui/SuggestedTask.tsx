import { useEffect, useMemo, useState } from 'react'
import { Text, View } from 'react-native'
import type { Client, Room, SuggestedTask, TaskAction } from '../data/client'
import { useCopy } from '../i18n'
import { CopyFeedback } from './chatInteraction'
import { Action, Icon, Press, Sheet, u, usePalette } from './design'

type Props = { c: Client; r: Room }
type Options = 'options' | 'here' | 'dismiss'

// A task is a proposal identified by the host. Plain wrap-up choices still
// send the selected label through the regular suggestion path.
export function TaskCard({ c,r,task }: Props & { task: SuggestedTask }) {
  const t = useCopy(), p = usePalette()
  const [sheet, setSheet] = useState<Options>()
  const [copied, setCopied] = useState(false)
  const feedback = useMemo(() => new CopyFeedback(), [])
  useEffect(() => feedback.cancel, [feedback])
  if (r.taskResult?.id === task.id && r.action !== 'session.task') return null
  const offers = (choice: TaskAction) => c.capability(r, 'session.task') && !!task.actions?.includes(choice)
  const send = (choice: TaskAction) => {
    setSheet(undefined)
    void c.useTask(r,task,choice)
  }
  const start = offers('start'), here = offers('here'), dismiss = offers('dismiss')
  const actions = (
    <>
      {here && <Action text={t('task.here')} kind="bare" disabled={!c.canUseTask(r,task,'here')}
        onPress={() => setSheet('here')} />}
      {start && <Action text={t('task.start')} disabled={!c.canUseTask(r,task,'start')}
        onPress={() => send('start')} />}
    </>
  )
  return (
    <View style={{ width:'100%', overflow:'hidden', borderRadius:16, backgroundColor:p.surface,
      borderWidth:1, borderColor:p.border, marginTop:6 }}>
      <Text style={[u.note,{ color:p.sub, backgroundColor:p.code, paddingHorizontal:14, paddingVertical:9 }]}>
        {t('task.title')}
      </Text>
      <View style={{ paddingHorizontal:14, paddingTop:12, paddingBottom:10, gap:6 }}>
        <View style={{ ...u.line, alignItems:'flex-start' }}>
          <Text selectable style={[u.font,u.fill,{ color:p.text, fontWeight:'600' }]}>{task.title}</Text>
          {dismiss && <Press compact label={t('task.withdraw')} hitSlop={7}
            disabled={!c.canUseTask(r,task,'dismiss')} onPress={() => setSheet('dismiss')}>
            <Icon icon="close" color={p.sub} size={17}/>
          </Press>}
        </View>
        <Text selectable numberOfLines={3} style={[u.note,{ color:p.sub }]}>{task.prompt}</Text>
        <View style={{ ...u.line, gap:6, flexWrap:'wrap', justifyContent:'flex-end', marginTop:4 }}>
          <Press compact style={{ marginRight:'auto', minHeight:36, justifyContent:'center' }} label={t('task.options')}
            onPress={() => setSheet('options')}><Text style={[u.note,{color:p.text}]}>{t('task.options')}</Text></Press>
          {actions}
        </View>
      </View>
      {sheet && <Sheet close={() => setSheet(undefined)}
        title={t(sheet === 'here' ? 'task.here' : sheet === 'dismiss' ? 'task.withdraw' : 'task.title')}>
        <Text selectable style={[u.font,{color:p.text, fontWeight:'600'}]}>{task.title}</Text>
        <Text selectable style={[u.font,{color:p.sub}]}>{task.prompt}</Text>
        {sheet === 'options' ? <>
          <Action text={t(copied ? 'task.copied' : 'task.copy')} kind="soft"
            onPress={() => void feedback.copy(() => c.copy(task.prompt), setCopied)} />
          {actions}
          {dismiss && <Action text={t('task.withdraw')} kind="danger" disabled={!c.canUseTask(r,task,'dismiss')}
            onPress={() => setSheet('dismiss')}/>}
        </> : <>
          <Text style={[u.note,{color:p.sub}]}>{t(sheet === 'here' ? 'task.hereHint' : 'task.withdrawHint')}</Text>
          <Action text={t(sheet === 'here' ? 'task.here' : 'task.withdraw')} kind={sheet === 'here' ? 'main' : 'dangerSolid'}
            disabled={!c.canUseTask(r,task,sheet)} onPress={() => send(sheet)} />
        </>}
      </Sheet>}
    </View>
  )
}

export function TaskResult({r}: {r:Room}) {
  const p = usePalette(), t = useCopy()
  const receipt = r.taskResult
  if (!receipt || r.action === 'session.task') return null
  const {state} = receipt
  return <View style={{gap:5, paddingVertical:6}}>
    <Text accessibilityLiveRegion="polite" style={[u.note,{color:p.sub}]}>
      {t(state === 'start' ? 'task.started' : state === 'dismiss' ? 'task.withdrawn' :
          state === 'here' ? 'task.sent' : 'task.unknown')}
    </Text>
    {state === 'unknown' && <Text selectable style={[u.note,{color:p.sub}]}>{receipt.prompt}</Text>}
  </View>
}
