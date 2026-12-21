import { switchState } from './switch.js'
import { api, button, element as e, field, form, input } from './dom.js'
import { locale, t } from './i18n.js'
import { select } from './select.js'

const path = '/api/admin/backups'
const states = {
  queued: t('等待执行'), running: t('正在备份…'), verified: t('校验通过'),
  failed: t('备份失败，请检查存储空间和数据完整性'),
  rotation: t('校验通过，清理旧备份失败'),
  destination: t('备份目录不可用，请检查路径、权限和剩余空间'),
  interrupted: t('上一次备份已中断'),
}
const days = [t('每天'), t('每周日'), t('每周一'), t('每周二'), t('每周三'), t('每周四'), t('每周五'), t('每周六')]
const time = new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'short', timeZone: 'Asia/Shanghai' })
const when = seconds => time.format(seconds * 1000)
const line = (label, ...values) => e('p', {}, e('strong', {}, label), '　', values.join(' · '))

export async function loadBackupSettings(section, userId) {
  const retry = () => loadBackupSettings(section, userId)
  const error = e('p', { class: 'workspace-settings-error', role: 'alert' })
  function show(data, message) {
    if (!section.isConnected) return
    if (data.userId !== userId) {
      section.replaceChildren(e('p', { role: 'alert' }, t('账号已切换，请刷新页面')))
      return
    }
    const { last, targets, revision, verifiedRun } = data
    const active = ['running', 'queued'].includes(last?.state)
    const details = run => [run.target, when(run.finished || run.started),
      ...(run.finished ? [t`耗时 ${run.finished - run.started} 秒`] : []),
      ...(run.bytes ? [t`${run.bytes.toLocaleString(locale)} 字节`] : [])]
    const status = e('section', { class: 'settings-card', 'aria-live': 'polite' },
      e('h2', {}, t('备份状态')),
      last ? line(states[last.state], ...details(last)) : e('p', {}, t('还没有执行过备份')),
      verifiedRun && last?.state !== 'verified' ? line(t('最近校验通过'), ...details(verifiedRun)) : null,
      data.failures ? line(t('连续异常次数'), data.failures) : null,
      data.next ? line(t('下次执行'), when(data.next)) : null,
      data.paused ? e('p', { role: 'alert' }, t('备份已暂停，请重新选择目录并保存设置')) : null,
      error)
    if (active) {
      section.replaceChildren(status)
      setTimeout(() => { if (status.isConnected) retry() }, 1200)
      return
    }
    if (!targets.length) status.append(e('p', {}, t('请在服务器配置文件中设置 backup_directories 并重启服务')))
    section.replaceChildren(status)
    if (!targets.length && !data.target) return

    const enabled = input('enabled', { type: 'checkbox', checked: data.enabled })
    const target = select('target', [['', t('不使用备份目录')], ...targets.map(alias => [alias, alias])])
    target.value = data.target || targets[0] || ''
    const weekday = select('weekday', days.map((day, i) => [i - 1, day]))
    weekday.value = data.weekday
    const at = input('at', { type: 'time', required: true, value: data.at })
    const retention = input('retention', { type: 'number', required: true, min: 1, max: 365, value: data.retention })
    const saved = e('p', { role: 'status', class: 'workspace-settings-saved' }, message || '')
    const run = button(t('立即备份'), () => submit('POST', { target: data.target }), { disabled: !data.target || data.paused })
    const settings = form(() => submit('PUT', {
      enabled: enabled.checked, target: target.value, weekday: Number(weekday.value), at: at.value, retention: Number(retention.value),
    }), [field(t('备份目录'), target), e('label', { class: 'workspace-settings-check' }, enabled, t('启用定时备份')),
      field(t('执行频率'), weekday), field(t('执行时间（北京时间）'), at), field(t('保留份数'), retention), saved], t('保存备份设置'))
    const save = settings.querySelector('button[type=submit]')
    let busy = false
    async function submit(method, fields) {
      if (busy || !status.isConnected) return
      busy = save.disabled = run.disabled = true
      error.replaceChildren()
      saved.textContent = ''
      try {
        const next = await api(method === 'POST' ? path + '/run' : path, { method, body: { ...fields, userId, revision } })
        if (status.isConnected) show(next, method === 'PUT' ? t('备份设置已保存') : '')
      } catch (failure) {
        busy = save.disabled = false
        error.replaceChildren(failure.message, ' ', button(t('刷新'), retry))
      }
    }
    function dirty() {
      saved.textContent = ''
      run.disabled = true
    }
    settings.addEventListener('input', dirty)
    settings.addEventListener('change', dirty)
    status.append(run, e('p', {}, t('请先保存目录。立即备份也会按保留份数清理该目录下的旧备份。')))
    section.append(e('section', { class: 'settings-card' }, e('h2', {}, t('备份计划'), ' · ', data.paused ? t('已暂停') : switchState(data.enabled)), settings))
  }

  try {
    show(await api(path))
  } catch (failure) {
    error.textContent = failure.message
    section.replaceChildren(error, button(t('重试'), retry))
  }
}
