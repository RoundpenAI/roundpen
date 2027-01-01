import { memo, type ComponentProps } from 'react'
import { MarkdownRender } from '@douyinfe/semi-ui-19'
import type { Element, Root } from 'hast'
import { useT } from '../i18n'

function MarkdownLink({ href, title, children, ...rest }: ComponentProps<'a'>) {
  if (!href) return <>{children}</>
  // A color annotation is presentation only. Never pass user CSS to the DOM.
  const color = /^color:(red|orange|green|blue|purple)$/i.exec(href)?.[1]
  if (color) return <span className="md-color" data-color={color.toLowerCase()}>{children}</span>
  let url: URL
  try { url = new URL(href, document.baseURI) } catch { return <>{children}</> }
  if (!['http:', 'https:', 'mailto:', 'tel:'].includes(url.protocol)) return <>{children}</>
  return <a {...rest} href={href} title={title} target="_blank" rel="noopener noreferrer">{children}</a>
}

const alerts = { note: 'blue', tip: 'green', important: 'purple', warning: 'orange', caution: 'red' } as const
type Alert = keyof typeof alerts

// Transform parsed blockquotes only. Examples inside code and literal text
// remain unchanged, including during partial streamed replies.
function markAlerts() {
  function visit(node: Root | Element) {
    if (node.type === 'element' && node.tagName === 'blockquote') {
      const first = node.children.find(child => child.type === 'element')
      const text = first?.tagName === 'p' && first.children[0]
      if (text && text.type === 'text') {
        const marker = /^\[!(NOTE|TIP|IMPORTANT|WARNING|CAUTION)\][ \t]*(?:\r?\n|$)/i.exec(text.value)
        if (marker) {
          node.properties['data-alert'] = marker[1].toLowerCase()
          text.value = text.value.slice(marker[0].length)
          if (!text.value) first.children.shift()
          if (!first.children.length) node.children.splice(node.children.indexOf(first), 1)
        }
      }
    }
    for (const child of node.children) if (child.type === 'element') visit(child)
  }
  return visit
}

function MarkdownQuote({ children, ...props }: ComponentProps<'blockquote'> & { 'data-alert'?: Alert }) {
  const t = useT()
  const alert = props['data-alert']
  if (!alert) return <blockquote {...props}>{children}</blockquote>
  return <blockquote className="md-alert" data-color={alerts[alert]}>
    <strong className="md-color">{t(`markdown.${alert}`)}</strong>
    {children}
  </blockquote>
}

const components = { a: MarkdownLink, blockquote: MarkdownQuote }
const plugins = [markAlerts]

export const AppMarkdown = memo(function AppMarkdown({ raw, className = '' }: { raw: string; className?: string }) {
  return <MarkdownRender className={'rp-markdown ' + className} format="md" raw={raw}
    components={components} rehypePlugins={plugins} />
})
