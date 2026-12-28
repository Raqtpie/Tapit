import { Alert } from 'react-native'
import { t } from '../i18n'
import { type Client, type Desktop, errorText, pairingSuffix } from '../data/client'

export function confirmForget(c: Client, d: Desktop) {
  Alert.alert(
    t('device.forget.title', { name: d.name || pairingSuffix(d.device) }),
    t('device.forget.message', { suffix: pairingSuffix(d.device) }),
    [
      { text: t('common.cancel'), style: 'cancel' },
      {
        text: t('device.forget.confirm'),
        style: 'destructive',
        onPress: () =>
          void c.forget(d).catch((e) => Alert.alert(t('common.actionIncomplete'), errorText(e))),
      },
    ],
  )
}
