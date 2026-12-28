import { memo, useMemo } from 'react'
import { Text } from 'react-native'
import { codeRuns, type CodeRun, type Tone } from '../data/syntax'
import { usePalette } from './design'

const light: Record<Tone, string> = {
  keyword: '#7C3EB6', type: '#11628D', function: '#195CC1', property: '#075F80',
  string: '#087044', literal: '#AC490F', comment: '#677285', add: '#117143', del: '#B52D3C',
}
const dark: Record<Tone, string> = {
  keyword: '#CDABFF', type: '#7BD3E7', function: '#8DBEFF', property: '#8ACBE8',
  string: '#8AD9A3', literal: '#FFB879', comment: '#9CA7BA', add: '#77DFAB', del: '#FF9AA7',
}

// Always used inside a single selectable native Text. Runs only change the
// foreground color, leaving font metrics, selection and wrapping to the parent.
export function CodeSpans({ runs }: { runs: readonly CodeRun[] }) {
  const ink = usePalette().dark ? dark : light
  return <>{runs.map(({ text, tone }, i) =>
    tone ? <Text key={i} style={{ color: ink[tone] }}>{text}</Text> : text,
  )}</>
}

export const Syntax = memo(function Syntax({
  text, language, growing,
}: { text: string; language?: string; growing?: boolean }) {
  // While streaming, the unfinished line stays visible immediately. Only
  // reparse the block on a line boundary or when the fence closes.
  const stable = growing ? text.slice(0, text.lastIndexOf('\n') + 1) : text
  const runs = useMemo(() => codeRuns(stable, language), [stable, language])
  return <><CodeSpans runs={runs} />{text.slice(stable.length)}</>
})
