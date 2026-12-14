// Renders web/public/favicon.svg into fnOS app icons and PWA/touch icons.
// The Playwright client comes from web/node_modules; the browser is the remote
// browserless at browserless.eaxi.com (no local browser install). Run from the
// repo root:
//   node deploy/fnos/scripts/gen-icons.mjs
import { readFile } from 'node:fs/promises'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from '../../../web/node_modules/playwright/index.mjs'

const browserWS = process.env.ROUNDPEN_BROWSERLESS_WS
  ?? 'wss://browserless.eaxi.com/chrome/playwright'

const here = path.dirname(fileURLToPath(import.meta.url))
const repo = path.resolve(here, '../../..')
const svg = await readFile(path.join(repo, 'web/public/favicon.svg'), 'utf8')

const targets = [
  [64, path.join(here, '..', 'ICON.PNG')],
  [256, path.join(here, '..', 'ICON_256.PNG')],
  [64, path.join(here, '..', 'app/ui/images/icon_64.png')],
  [256, path.join(here, '..', 'app/ui/images/icon_256.png')],
  [180, path.join(repo, 'web/public/apple-touch-icon.png')],
  [192, path.join(repo, 'web/public/icon-192.png')],
  [512, path.join(repo, 'web/public/icon-512.png')],
]

const browser = await chromium.connect(browserWS)
for (const [size, out] of targets) {
  const page = await browser.newPage({
    viewport: { width: size, height: size },
    deviceScaleFactor: 1,
  })
  // Warm cream plate behind the open play mark so maskable / home-screen
  // icons keep the Runs accent without a harsh dark square.
  await page.setContent(
    `<!doctype html><style>
      html,body{margin:0;width:${size}px;height:${size}px;background:#fff7ec}
      svg{width:${size * 0.72}px;height:${size * 0.72}px;display:block;margin:${size * 0.14}px auto}
    </style>${svg}`,
  )
  await page.screenshot({ path: out, type: 'png', omitBackground: false })
  await page.close()
  console.log(`${path.relative(repo, out)} (${size}x${size})`)
}
await browser.close()
