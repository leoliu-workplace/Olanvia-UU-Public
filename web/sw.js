// Keep code and styles tied to the HTML release. The previous worker must
// let newly deployed URLs reach the network before this worker takes over.
const revision = '2026.12.28-30'
const version = 'olanvia-ui-' + revision
const files = [
  '/',
  '/app.js',
  '/report.js',
  '/timing.js',
  '/unlock.css',
  '/unlock.js',
  '/panels.js',
  '/pointer.js',
  '/cross.js',
  '/cursor.svg?v=mac1',
  '/cursor-win.svg?v=win1',
  '/keyboard.js',
  '/keyboard.css',
  '/viewer.js',
  '/viewport.js',
  '/viewer.css',
  '/style.css',
  '/mobile.css',
  '/glass.css',
  '/light.svg',
  '/mark.svg',
  '/mac.svg',
  '/win.svg',
  '/icons.svg',
  '/touch.png',
  '/touch-152.png',
  '/touch-167.png',
  '/icon-192.png',
  '/icon.png',
  '/app.webmanifest',
].map((name) => /\.(js|css)$/.test(name) ? name + '?v=' + revision : name)
self.addEventListener('install', (event) =>
  event.waitUntil(
    caches
      .open(version)
      .then((cache) => cache.addAll(files))
      .then(() => self.skipWaiting()),
  ),
)
self.addEventListener('activate', (event) =>
  event.waitUntil(
    (async () => {
      for (const key of await caches.keys())
        if (key.startsWith('olanvia-ui-') && key !== version) await caches.delete(key)
      await clients.claim()
    })(),
  ),
)
self.addEventListener('fetch', (event) => {
  const url = new URL(event.request.url)
  const key = url.pathname + url.search
  if (
    event.request.method !== 'GET' ||
    url.origin !== location.origin ||
    !files.includes(key)
  )
    return
  event.respondWith(
    (async () => {
      const cache = await caches.open(version)
      if (url.pathname === '/') {
        try {
          const res = await fetch(event.request, { signal: AbortSignal.timeout(2500) })
          if (res.ok || res.status === 403) return res
        } catch {}
      }
      return (await cache.match(key)) || fetch(event.request)
    })(),
  )
})
