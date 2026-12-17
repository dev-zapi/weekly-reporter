import { createContext, useContext, useLayoutEffect, type Dispatch, type SetStateAction } from 'react'
import { useLocation } from 'react-router'
import type { PageContext } from './api'

export type DockSource = { href: string; context: PageContext }
export type DockPage = DockSource & { locationKey: string }
export type DockNavigation = { agentDockSource?: DockSource; returnFromAgent?: PageContext }

export const AgentDockContext = createContext<Dispatch<SetStateAction<DockPage | null>> | null>(null)

export function useAgentDockPage(context: PageContext, returnHref?: string, enabled = true) {
  const setDock = useContext(AgentDockContext)
  const location = useLocation()
  const href = returnHref ?? `${location.pathname}${location.search}`
  const hint = JSON.stringify(context)

  useLayoutEffect(() => {
    if (!setDock || !enabled) return
    setDock({ href, context: JSON.parse(hint) as PageContext, locationKey: location.key })
    return () => setDock(null)
  }, [enabled, href, hint, location.key, setDock])
}
