import { renderToStaticMarkup } from 'react-dom/server'
import ReactMarkdown from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { describe, expect, it } from 'vitest'
import corpus from '../../../../../testdata/report-annotation-blocks.json'
import { annotationBlocks } from './blocks'
import { mapBlockText } from './dom-map'

describe('report annotation blocks', () => {
  for (const fixture of corpus) {
    it(`matches the shared block corpus and DOM mapping for ${fixture.name}`, () => {
      const root = document.createElement('div')
      root.innerHTML = renderToStaticMarkup(
        <ReactMarkdown remarkPlugins={[remarkGfm, annotationBlocks]}>{fixture.markdown}</ReactMarkdown>,
      )
      const blocks = [...root.querySelectorAll<HTMLElement>('[data-report-block]')].map((element) => {
        const block = JSON.parse(element.dataset.reportBlock!)
        expect(mapBlockText(element).text).toBe(block.text)
        return block
      })
      expect(blocks).toEqual(fixture.blocks)
    })
  }
})
