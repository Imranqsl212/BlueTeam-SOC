import { useState, useEffect, useRef } from 'react'
import { useRead } from './client'
import { checkedShift, shiftPath, type Shift, type ShiftScope } from './shift'

// Keep this read at workspace scope. Opening a case from another service
// must not regenerate the reviewed handoff underneath the dialog.
export function useHandoff(scope: ShiftScope, active: boolean, revoke: () => void) {
  const [generation, next] = useState(0)
  const entered = useRef(false)
  useEffect(() => {
    if (entered.current && !active) next((value) => value + 1)
    entered.current = active
  }, [active])
  const path = shiftPath(scope.environment, scope.minutes)
  const result = useRead<Shift>(
    active ? path : '',
    revoke,
    generation,
    0,
    JSON.stringify([scope.workspace, path, generation]),
  )
  const report = result && !result.failed ? checkedShift(result.data, scope) : undefined
  return { report, loading: !result, regenerate: () => next((value) => value + 1) }
}

export type HandoffRead = ReturnType<typeof useHandoff>
