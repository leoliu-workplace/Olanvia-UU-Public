'use strict'
// This bar is local to one active control session. Only completed characters
// and explicit key presses are sent. No clipboard reads or global key hooks.
const keyBar = $('#keys'), keyRow = $('#keyRow'), keyRail = $('#keyRail')
const keyGroups = [['main', '常用'], ['edit', '快捷'], ['nav', '导航'], ['fn', 'F 键']]
const keyNames = {
  Escape: 'Esc', Tab: 'Tab', ShiftLeft: 'Shift', ControlLeft: 'Ctrl', AltLeft: 'Alt', MetaLeft: 'Win',
  ArrowLeft: '←', ArrowUp: '↑', ArrowDown: '↓', ArrowRight: '→', Home: 'Home', End: 'End',
  PageUp: 'PgUp', PageDown: 'PgDn', Delete: 'Del', Backspace: '⌫', Enter: '回车', Space: '空格',
}
const keyDescriptions = {
  Enter: '回车', Backspace: '退格', Delete: '向前删除', ArrowLeft: '向左', ArrowUp: '向上',
  ArrowDown: '向下', ArrowRight: '向右', PageUp: '上一页', PageDown: '下一页', Home: '开头', End: '末尾',
}
const modifierNames = new Set(['MetaLeft', 'ControlLeft', 'ShiftLeft', 'AltLeft'])
const navKeys = ['ArrowLeft', 'ArrowUp', 'ArrowDown', 'ArrowRight', 'Home', 'End', 'PageUp', 'PageDown', 'Delete']
const fnKeys = Array.from({ length:12 }, (_, i) => 'F' + (i + 1))
const symbolCodes = new Map([
  [' ', 'Space'], [',', 'Comma'], ['.', 'Period'], ['/', 'Slash'], ['-', 'Minus'], ['=', 'Equal'],
  ['[', 'BracketLeft'], [']', 'BracketRight'], [';', 'Semicolon'], ["'", 'Quote'], ['\\', 'Backslash'], ['`', 'Backquote'],
])
const numberRow = [...'1234567890'].map(n => 'Digit' + n)
const letters = row => [...row].map(ch => 'Key' + ch)
const pcLetters = [
  numberRow, letters('QWERTYUIOP'), letters('ASDFGHJKL'),
  ['ShiftLeft',...letters('ZXCVBNM'),'Backspace'],
  ['symbols','Comma','Space','Period','ArrowLeft','ArrowRight','Enter'],
]
const pcSymbols = [
  numberRow, ['Backquote','Minus','Equal','BracketLeft','BracketRight','Backslash','Semicolon','Quote','Slash'],
  ['Home','PageUp','ArrowUp','ArrowDown','PageDown','End'],
  ['ShiftLeft','Comma','Period','Delete','Backspace'],
  ['symbols','ArrowLeft','Space','ArrowRight','Enter'],
]
const plainSymbols = new Map([...symbolCodes].map(([glyph, code]) => [code, glyph]))
const shiftedSymbols = new Map([...'1234567890`-=[]\\;\',./'].map((ch,i) =>
  [symbolCodes.get(ch) || 'Digit' + ch, '!@#$%^&*()~_+{}|:"<>?'[i]]))
// A real character to the left of the caret lets software keyboards report
// repeated deletion of an otherwise empty input. Never transmit this prefix.
const caretAnchor = '\u200b'
let keyboardState = null

function typingActive() {
  return !!keyboardState && keyboardState.owner === live && live?.ready && !live.view &&
    !keyBar.hidden && $('#backdrop').hidden && !document.hidden
}

function inputHint(state, text = '') {
  const k = keyboardState
  if (!k || k.owner !== live || k.pc) return
  const status = $('#imeStatus')
  const hint = $('#imeHint')
  const label = text || (state === 'ok' ? 'Windows 已接收' : state === 'wait' ? '等待电脑确认'
    : '先点电脑输入框，再在这里打字')
  status.dataset.state = state
  status.setAttribute('aria-label', label)
  hint.textContent = $('#viewer').classList.contains('narrow-height')
    ? ({idle:'直接输入',wait:'发送中',ok:'已接收',error:'未确认'})[state] : label
  clearTimeout(k.hintTimer)
  if (state === 'ok' || state === 'error') k.hintTimer = setTimeout(() => {
    if (keyboardState === k) inputHint('idle')
  }, state === 'error' ? 4500 : 1400)
}
function inputFailure(message) {
  inputHint('error', message)
  toast(message)
}
// Receipts carry only a per-session sequence number and a boolean. There is
// no retry queue: replaying a keystroke could repeat a destructive shortcut.
function sendTyping(packet, done) {
  const s = live
  if (!s?.ready || s.view || document.hidden) return
  const link = channel(s)
  const fail = message => done ? done(false, message) : inputFailure(message)
  if (!link || link.bufferedAmount > 65536 || (s.keyReceipts?.size || 0) >= 64)
    return fail('控制通道繁忙，未发送，请稍后再试')
  if (!s.keyboardV1) {
    if (!transmit(s, link, JSON.stringify(packet))) return fail('未发送，请检查连接')
    done?.(true)
    return
  }
  const id = s.keySerial = ((s.keySerial || 0) + 1) >>> 0 || 1
  const pending = s.keyReceipts ??= new Map()
  const owner = keyboardState
  function finish(ok, error) {
    const item = pending.get(id)
    if (!item) return
    clearTimeout(item.timer)
    pending.delete(id)
    if (s !== live) return
    if (!ok) return fail(error || 'Windows 未完整接收，请检查输入焦点和应用权限')
    if (done) done(true)
    else if (id === s.keySerial && keyboardState === owner) inputHint('ok')
  }
  // Long drafts can spend several seconds in Windows input methods. Do
  // not encourage a second submit while the first is still being processed.
  const timeout = 4500 + Math.min(20000, (packet.text?.length || 0) * 20)
  const timer = setTimeout(() => finish(false, '未收到 Windows 确认，请先核对电脑上的文字'), timeout)
  pending.set(id, {timer,finish})
  if (!done && owner && (pending.size === 1 || !owner.waitTimer)) {
    clearTimeout(owner.waitTimer)
    owner.waitTimer = setTimeout(() => {
      owner.waitTimer = null
      if (keyboardState === owner && pending.size) inputHint('wait')
    }, 240)
  }
  if (!transmit(s, link, JSON.stringify({...packet,inputID:id}))) finish(false, '未发送，请检查连接')
}

function sendComposedText() {
  const field = $('#message'), button = $('#sheet [data-do="sendText"]')
  if (!live?.ready || live.view || document.hidden || modal !== 'compose' || !field || !button || button.disabled) return
  const result = $('#messageResult')
  if (!field.value) {
    result.hidden = false
    result.textContent = '请先输入文字'
    field.focus()
    return
  }
  // The draft stays only in its original field while a receipt is pending.
  // Do not hide a newer dialog if an earlier receipt arrives late.
  button.disabled = true
  button.textContent = '正在写入…'
  field.readOnly = true
  result.hidden = true
  sendTyping({t:'text', text:field.value}, (ok, reason) => {
    if ($('#message') !== field || modal !== 'compose') return
    if (ok) {
      hideDialog()
      if (live?.keyboardV1) toast('Windows 已接收文字')
      return
    }
    button.disabled = field.readOnly = false
    button.textContent = '写入电脑'
    result.textContent = reason
    result.hidden = false
  })
}
function keyboardLayout(mac) {
  const primary = mac ? 'MetaLeft' : 'ControlLeft'
  const shortcuts = [
    ['A','全选'], ['C','复制'], ['V','粘贴'], ['Z','撤销'],
    [mac ? 'Z' : 'Y','重做',mac], ['X','剪切'], ['S','保存'], ['F','查找'],
  ].map(([letter, title, shift]) => ({
    title, code:'Key' + letter, keys:shift ? [primary, 'ShiftLeft'] : [primary],
    hint: (mac ? (shift ? '⇧⌘' : '⌘') : 'Ctrl+') + letter,
  }))
  return {
    labels: mac ? { ...keyNames, MetaLeft:'⌘', AltLeft:'⌥', ShiftLeft:'⇧' } : keyNames,
    main:['Escape','Tab',primary,'ShiftLeft','AltLeft',mac ? 'ControlLeft' : 'MetaLeft','Backspace','Enter'],
    computer:['Escape','Tab',primary,'AltLeft',mac ? 'ControlLeft' : 'MetaLeft','ArrowUp','ArrowDown','Delete'],
    edit:shortcuts, nav:navKeys, fn:fnKeys,
  }
}
function groupKeys(k) {
  return k.layout[k.pc && k.group === 'main' ? 'computer' : k.group]
}
function drawKeys() {
  const k = keyboardState
  if (!k) return
  const layout = k.layout
  keyBar.dataset.group = k.group
  $('#keyGroups').innerHTML = keyGroups.map(([name, label]) =>
    '<button type="button" data-do="keyGroup:' + name + '" aria-pressed="' + (name === k.group) + '">' +
    label + '</button>').join('')
  let row = ''
  if (mods.size && k.group !== 'main' && k.group !== 'edit') {
    row += action('key:clear', [...mods].map(m => layout.labels[m]).join('+') + ' ×', 'held', '取消已选组合键')
  }
  if (k.group === 'edit') {
    row += layout.edit.map((item, i) => action('keyShortcut:' + i,
      '<span>' + item.title + '</span><small>' + item.hint + '</small>', 'quick-key',
      '远端' + item.title + ' ' + item.hint)).join('')
  } else {
    row += groupKeys(k).map(code => {
      const label = layout.labels[code] || code
      const text = keyDescriptions[code] || (label === '⌘' ? 'Command' : label === '⌥' ? 'Option' : keyNames[code] || code)
      const held = modifierNames.has(code) ? ' aria-pressed="' + mods.has(code) + '"' : ''
      const cls = [mods.has(code) ? 'held' : '', /^[↑←→↓⌘⇧⌥⌫]$/.test(label) ? 'symbol-key' : ''].join(' ')
      return '<button type="button" data-do="key:' + code + '" class="' + cls + '" aria-label="远端' +
        text + '"' + held + '>' + label + '</button>'
    }).join('')
  }
  keyRow.innerHTML = row
  keyRail.scrollLeft = 0
  drawComputerKeys()
  requestAnimationFrame(keyOverflow)
}
function drawComputerKeys() {
  const k = keyboardState, tray = $('#pcKeys')
  tray.hidden = !k?.pc
  if (!k?.pc) return
  const shifted = mods.has('ShiftLeft')
  const rows = k.symbols ? pcSymbols : pcLetters
  tray.innerHTML = rows.map(row => '<div>' + row.map(code => {
    if (code === 'symbols') return action('key:symbols', k.symbols ? 'ABC' : '#+=', 'pc-wide', k.symbols ? '字母键' : '符号键')
    let label = k.layout.labels[code] || plainSymbols.get(code)
    if (code.startsWith('Key')) label = shifted ? code.slice(3) : code.slice(3).toLowerCase()
    else if (code.startsWith('Digit')) label = code.slice(5)
    if (shifted && shiftedSymbols.has(code)) label = shiftedSymbols.get(code)
    const style = code === 'Space' ? 'pc-space' : code === 'ShiftLeft' && shifted ? 'held pc-wide'
      : ['ShiftLeft','Enter','Backspace'].includes(code) ? 'pc-wide' : ''
    return action('key:' + code, esc(label), style + (label === '⇧' ? ' symbol-key' : ''),
      '远端' + (keyDescriptions[code] || keyNames[code] || label))
  }).join('') + '</div>').join('')
}
function setModeLabel(pc) {
  const b = $('#keyMode')
  b.innerHTML = pc ? '输入法' : '电脑<span class="mode-suffix">键盘</span>'
  b.setAttribute('aria-label', pc ? '切换到系统输入法' : '切换到电脑键盘')
}
function switchKeyboardMode() {
  if (!typingActive()) return
  const k = keyboardState
  flushComposition(k)
  stopKeyRepeat()
  mods.clear()
  k.pc = !k.pc
  k.symbols = k.composing = false
  k.echo = k.accepted = null
  k.coverWidth = 0
  k.group = 'main'
  clearTimeout(k.closeTimer)
  clearTimeout(k.blurTimer)
  k.closeTimer = 0
  $('#viewer').classList.toggle('pc-keys', k.pc)
  setModeLabel(k.pc)
  if (k.pc) {
    ime.blur()
    ime.readOnly = true
    ime.value = ''
  } else {
    ime.readOnly = false
    inputHint('idle')
    armIME()
    ime.focus({preventScroll:true})
  }
  drawKeys()
  layoutKeyboard(window.visualViewport?.height || innerHeight)
  settleLayout()
}
function keyOverflow() {
  if (keyBar.hidden) return
  keyRail.classList.toggle('more-left', keyRail.scrollLeft > 1)
  keyRail.classList.toggle('more-right', keyRail.scrollWidth - keyRail.clientWidth - keyRail.scrollLeft > 1)
}
keyRail.addEventListener('scroll', keyOverflow, {passive:true})
function layoutKeyboard(h) {
  const k = keyboardState
  if (!k) return
  const viewer = $('#viewer'), w = innerWidth
  const covered = innerHeight - h > 105
  viewer.classList.toggle('soft-keys', covered)
  viewer.classList.toggle('compact-keys', (h < (k.pc ? 555 : 338) && w >= 570) || h < 192)
  const narrow = !k.pc && h < 230 && w >= 700
  if (viewer.classList.contains('narrow-height') !== narrow) {
    viewer.classList.toggle('narrow-height', narrow)
    inputHint($('#imeStatus').dataset.state || 'idle')
  }
  keyOverflow()
  if (k.pc) return
  // Safari may retract its keyboard without blurring the input. Wait out
  // rotation, browser chrome animations and transient IME candidate rows.
  if (covered) {
    k.coverWidth = w
    clearTimeout(k.closeTimer)
    k.closeTimer = 0
  } else if (k.coverWidth && Math.abs(k.coverWidth - w) > 30) {
    k.coverWidth = 0
  } else if (k.coverWidth && !k.closeTimer) {
    k.closeTimer = setTimeout(() => {
      if (keyboardState !== k) return
      k.closeTimer = 0
      if (!k.composing && Math.abs(k.coverWidth - innerWidth) < 30 &&
          innerHeight - (window.visualViewport?.height || innerHeight) < 80) closeKeyboard()
    }, 300)
  }
}
function armIME() {
  if (ime.value !== caretAnchor) ime.value = caretAnchor
  if (ime.selectionStart !== 1 || ime.selectionEnd !== 1) ime.setSelectionRange(1, 1)
  $('#imeHint').hidden = false
}
function openKeyboard() {
  if (!live?.ready || live.view || document.hidden || !$('#backdrop').hidden || keyboardState) return
  if (live.cross?.mode || live.cross?.pending) leaveCross(live)
  if (mouseHeld || touches.size || live.remoteKeys?.size || mods.size) release()
  keyboardState = { owner:live, group:'main', layout:keyboardLayout(live.d.ID === 'mac') }
  inputHint('idle')
  setModeLabel(false)
  keyBar.hidden = false
  $('#viewer').classList.add('typing')
  drawKeys()
  ime.readOnly = false
  armIME()
  // The initial focus must stay in the original user gesture on iOS.
  ime.focus({preventScroll:true})
  layoutKeyboard(window.visualViewport?.height || innerHeight)
  settleLayout()
}
function closeKeyboard(releaseInput = true) {
  const k = keyboardState
  if (!k) return
  if (releaseInput && typingActive()) flushComposition(k)
  clearTimeout(k.commitTimer)
  clearTimeout(k.closeTimer)
  clearTimeout(k.blurTimer)
  clearTimeout(k.hintTimer)
  clearTimeout(k.echoTimer)
  clearTimeout(k.waitTimer)
  k.echo = k.pending = null
  stopKeyRepeat()
  keyboardState = null
  mods.clear()
  keyBar.hidden = true
  ime.blur()
  ime.readOnly = true
  ime.value = ''
  $('#viewer').classList.remove('typing','soft-keys','compact-keys','pc-keys','narrow-height')
  $('#pcKeys').replaceChildren()
  $('#pcKeys').hidden = true
  if (releaseInput && live === k.owner && !live.view) release()
  settleLayout()
}
function resetKeyboardKeys() {
  stopKeyRepeat()
  if (keyboardState) {
    keyboardState.clickMods = null
    drawKeys()
  }
}
function clearModifiers() {
  if (!mods.size) return
  mods.clear()
  drawKeys()
}
function tapKey(code, modifiers = [...mods]) {
  if (!typingActive()) return
  if (live.keyboardV1) {
    const bits = {ControlLeft:1,ShiftLeft:2,AltLeft:4,MetaLeft:8}
    sendTyping({t:'tap',code,mods:modifiers.reduce((mask, m) => mask | bits[m], 0)})
    clearModifiers()
    return
  }
  if (!channel(live)) {
    clearModifiers()
    return inputFailure('控制通道暂未就绪，请稍后再试')
  }
  // Arm modifiers on this device only. A lost focus or a long pause between
  // buttons must never leave Ctrl/Command pressed on the host.
  for (const mod of modifiers) key(mod, true)
  key(code, true)
  key(code, false)
  for (let i = modifiers.length - 1; i >= 0; --i) key(modifiers[i], false)
  clearModifiers()
}
function keyClickModifiers(down, button) {
  const k = keyboardState
  if (!typingActive()) return
  if (down && mods.size && !k.clickMods) {
    k.clickMods = {button, keys:[...mods]}
    for (const mod of k.clickMods.keys) key(mod, true)
    clearModifiers()
  } else if (!down && k.clickMods?.button === button) {
    for (const mod of k.clickMods.keys.reverse()) key(mod, false)
    k.clickMods = null
  }
}
function handleKeyAction(actionName, id) {
  if (!typingActive()) return
  const k = keyboardState
  flushComposition(k)
  if (actionName === 'keyGroup') {
    if (!keyGroups.some(([name]) => name === id)) return
    if (id === 'edit') mods.clear()
    k.group = id
    drawKeys()
  } else if (k.composing) {
    return
  } else if (actionName === 'keyShortcut') {
    const item = k.layout.edit[Number(id)]
    if (item && k.group === 'edit') tapKey(item.code, item.keys)
  } else if (id === 'symbols' && k.pc) {
    k.symbols = !k.symbols
    drawComputerKeys()
  } else if (id === 'clear') {
    clearModifiers()
  } else if (groupKeys(k).includes(id) ||
      (k.pc && (k.symbols ? pcSymbols : pcLetters).some(row=>row.includes(id)))) {
    if (modifierNames.has(id)) {
      if (mods.has(id)) mods.delete(id)
      else mods.add(id)
      drawKeys()
    } else tapKey(id)
  }
  if (!k.pc && document.activeElement !== ime) ime.focus({preventScroll:true})
}

// Keep the native keyboard and IME candidate list while touching the strip.
// Let the scroll view claim a horizontal drag before starting key repeat.
function stopKeyRepeat() {
  const k = keyboardState
  if (!k?.press) return
  clearTimeout(k.press.timer)
  if (k.press.repeated) {
    const button = k.press.button
    k.skipClick = button
    setTimeout(() => { if (k.skipClick === button) k.skipClick = null }, 380)
  }
  k.press = null
}
keyBar.addEventListener('mousedown', e => { if (e.target !== ime) e.preventDefault() })
stage.addEventListener('pointerdown', e => {
  if (typingActive()) e.preventDefault()
}, true)
keyBar.addEventListener('pointerdown', e => {
  if (!typingActive()) return
  const button = e.target.closest('button')
  if (!button || e.button !== 0) return
  e.preventDefault()
  stopKeyRepeat()
  const k = keyboardState
  k.skipClick = null
  const code = button.dataset.do.split(':')[1]
  if (k.composing || mods.size || !/^(Backspace|ArrowLeft|ArrowRight|ArrowUp|ArrowDown)$/.test(code)) return
  const press = k.press = {button, id:e.pointerId, x:e.clientX, y:e.clientY}
  try { button.setPointerCapture?.(e.pointerId) } catch { return stopKeyRepeat() }
  function repeat() {
    if (!typingActive() || keyboardState !== k || k.press !== press || !button.isConnected ||
        (!button.matches(':active') && e.pointerType === 'mouse')) return
    press.repeated = true
    tapKey(code)
    press.timer = setTimeout(repeat, 75)
  }
  press.timer = setTimeout(repeat, 410)
})
keyBar.addEventListener('pointermove', e => {
  const p = keyboardState?.press
  if (p?.id === e.pointerId && Math.hypot(e.clientX-p.x, e.clientY-p.y) > 10) stopKeyRepeat()
})
for (const kind of ['pointerup','pointercancel','lostpointercapture'])
  keyBar.addEventListener(kind, stopKeyRepeat)
keyBar.addEventListener('click', e => {
  if (keyboardState?.skipClick && e.target.closest('button') === keyboardState.skipClick) {
    e.stopPropagation()
    keyboardState.skipClick = null
  }
})

ime.addEventListener('blur', () => {
  const k = keyboardState
  if (!k || k.pc) return
  // A toolbar tap in WebKit may momentarily change the focused element.
  clearTimeout(k.blurTimer)
  k.blurTimer = setTimeout(() => {
    if (k === keyboardState && !k.pc && document.activeElement !== ime) closeKeyboard()
  }, 160)
})
function plainText() {
  return ime.value.startsWith(caretAnchor) ? ime.value.slice(1) : ime.value
}
ime.addEventListener('click', () => {
  if (typingActive() && !keyboardState.composing && !plainText()) armIME()
})
function commitText(text) {
  if (!typingActive()) return
  armIME()
  if (!text) return
  if (mods.size && (symbolCodes.has(text) || /^[a-z0-9]$/i.test(text))) {
    const code = symbolCodes.get(text) || (/^[0-9]$/.test(text) ? 'Digit' + text : 'Key' + text.toUpperCase())
    tapKey(code)
    return
  }
  clearModifiers()
  // Keep each Unicode message under both native backends' length limits.
  let part = ''
  for (const ch of text) {
    if (part.length + ch.length > 1000) {
      sendTyping({ t:'text', text:part })
      part = ''
    }
    part += ch
  }
  if (part) sendTyping({ t:'text', text:part })
}
function expectEcho(k, text, origin) {
  clearTimeout(k.echoTimer)
  k.echo = text ? {text, origin} : null
  if (k.echo) k.echoTimer = setTimeout(() => { k.echo = null }, 140)
}
function flushComposition(k) {
  if (k.pending == null || keyboardState !== k) return
  clearTimeout(k.commitTimer)
  const text = k.pending
  k.pending = null
  commitText(text)
  expectEcho(k, text, 'composition')
}
ime.addEventListener('compositionstart', () => {
  if (!typingActive() || keyboardState.pc) return
  const k = keyboardState
  flushComposition(k)
  k.echo = k.accepted = null
  k.composing = true
  $('#imeHint').hidden = true
})
ime.addEventListener('compositionend', e => {
  if (!typingActive() || keyboardState.pc) return
  const k = keyboardState
  k.composing = false
  // WebKit can report an empty end after a separate, successful candidate
  // input. Never use the earlier unconfirmed phonetic spelling on cancellation.
  if (k.accepted != null) {
    k.accepted = null
    armIME()
    return
  }
  k.pending = e.data || ''
  clearTimeout(k.commitTimer)
  k.commitTimer = setTimeout(() => flushComposition(k), 0)
})
function editKey(code, source) {
  const k = keyboardState, now = performance.now()
  flushComposition(k)
  if (k.lastEdit?.code === code && k.lastEdit.source !== source && now - k.lastEdit.at < 35) return
  k.lastEdit = {code, source, at:now}
  tapKey(code)
}
function imeEditType(type) {
  if (type === 'insertParagraph' || type === 'insertLineBreak') return 'Enter'
  if (type === 'deleteContentBackward') return 'Backspace'
  if (type === 'deleteContentForward') return 'Delete'
}
ime.addEventListener('beforeinput', e => {
  if (!typingActive() || keyboardState.pc || e.isComposing || keyboardState.composing || !e.cancelable ||
      e.defaultPrevented) return
  const k = keyboardState
  const code = imeEditType(e.inputType)
  if (code) {
    e.preventDefault()
    editKey(code, 'beforeinput')
  } else if (e.inputType === 'insertText' && e.data) {
    // Consume committed text in the same gesture. This also covers iOS
    // keyboards that send beforeinput without changing the DOM value.
    e.preventDefault()
    const lastCandidate = k.pending
    flushComposition(k)
    if (lastCandidate !== e.data) commitText(e.data)
    expectEcho(k, e.data, 'before')
  }
})
ime.addEventListener('input', e => {
  if (!typingActive() || keyboardState.pc) return
  const k = keyboardState, kind = e.inputType || ''
  // Engines which don't expose insertFromComposition may leave inputType
  // empty. Only treat it as a candidate inside the current composition.
  const candidate = kind === 'insertFromComposition' ||
    (!kind && !e.isComposing && !!e.data && (k.composing || k.pending != null || k.echo?.origin === 'composition'))
  const text = (candidate || kind === 'insertText' ? e.data : '') || plainText() || e.data || ''
  if (!candidate && (e.isComposing || (k.composing && kind !== 'insertText'))) {
    $('#imeHint').hidden = !!plainText()
    return
  }
  if (k.composing) {
    if (!text) return
    k.composing = false
    k.accepted = true
    commitText(text)
    expectEcho(k, text, 'composition')
    return
  }
  const code = imeEditType(e.inputType)
  if (k.pending != null) {
    const isCommit = candidate || (!code && text && text === k.pending)
    if (isCommit && text) k.pending = text
    flushComposition(k)
    if (isCommit) return
  }
  // Coalesce only the paired notification, never two independent keystrokes.
  const echo = k.echo
  k.echo = null
  if (echo && echo.text === text &&
      (candidate || kind === 'insertCompositionText' || (kind === 'insertText' && echo.origin === 'before'))) {
    armIME()
    return
  }
  if (kind === 'deleteByComposition' || kind === 'deleteCompositionText') {
    armIME()
    return
  }
  if (code) {
    armIME()
    editKey(code, 'input')
  } else {
    commitText(text)
    if (candidate) expectEcho(k, text, 'composition')
  }
})
ime.addEventListener('keydown', e => {
  if (!typingActive() || keyboardState.pc || e.isComposing || keyboardState.composing || e.keyCode === 229) return
  let code = !e.code || e.code === 'Unidentified' ? e.key : e.code
  if (code === 'Escape') {
    e.preventDefault()
    closeKeyboard()
    return
  }
  if (code === 'NumpadEnter') code = 'Enter'
  if (['Enter','Backspace','Delete','Tab',...navKeys,...fnKeys].includes(code)) {
    e.preventDefault()
    editKey(code, 'keydown')
  }
})
window.addEventListener('keydown', e => {
  if (keyboardState?.pc && typingActive() && (e.code === 'Escape' || e.key === 'Escape') &&
      !e.isComposing && !e.defaultPrevented) {
    e.preventDefault()
    closeKeyboard()
  }
})
