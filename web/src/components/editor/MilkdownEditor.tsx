import { useImperativeHandle, type Ref } from 'react'
import { Editor, rootCtx, defaultValueCtx, editorViewOptionsCtx } from '@milkdown/kit/core'
import { commonmark } from '@milkdown/kit/preset/commonmark'
import { gfm } from '@milkdown/kit/preset/gfm'
import { listener, listenerCtx } from '@milkdown/kit/plugin/listener'
import { getMarkdown } from '@milkdown/kit/utils'
import { Milkdown, MilkdownProvider, useEditor } from '@milkdown/react'
import { nord } from '@milkdown/theme-nord'
import '@milkdown/theme-nord/style.css'
import styles from './MilkdownEditor.module.css'

export interface MilkdownEditorHandle {
  readMarkdown: () => string | undefined
}

interface MilkdownEditorProps {
  editorRef?: Ref<MilkdownEditorHandle>
  value: string
  onChange: (value: string) => void
  placeholder?: string
  readOnly?: boolean
}

function MilkdownEditorInner({ editorRef, value, onChange, placeholder = 'Start writing your report...', readOnly = false }: MilkdownEditorProps) {
  const { get } = useEditor((root) =>
    Editor.make()
      .config(nord)
      .config((ctx) => {
        ctx.set(rootCtx, root)
        ctx.set(defaultValueCtx, value || placeholder)

        if (readOnly) {
          ctx.update(editorViewOptionsCtx, (prev) => ({
            ...prev,
            editable: () => false,
          }))
        } else {
          ctx.get(listenerCtx).markdownUpdated((ctx, markdown) => {
            onChange(markdown)
          })
        }
      })
      .use(commonmark)
      .use(gfm)
      .use(listener)
  )

  useImperativeHandle(editorRef, () => ({
    readMarkdown: () => get()?.action(getMarkdown()),
  }), [get])

  return <Milkdown />
}

export function MilkdownEditor({ editorRef, value, onChange, placeholder, readOnly }: MilkdownEditorProps) {
  return (
    <MilkdownProvider>
      <div
        className={`${styles.editor} min-h-[400px] border rounded-md p-4 ${!readOnly ? 'focus-within:ring-2 focus-within:ring-ring focus-within:ring-offset-2' : ''}`}
        style={{ fontFamily: 'var(--font-editor)' }}
      >
        <MilkdownEditorInner editorRef={editorRef} value={value} onChange={onChange} placeholder={placeholder} readOnly={readOnly} />
      </div>
    </MilkdownProvider>
  )
}
