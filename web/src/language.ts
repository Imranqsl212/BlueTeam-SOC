import { createContext, useContext } from 'react'

export const Language = createContext<'en' | 'ru'>('en')

export function useRussian() {
  return useContext(Language) === 'ru'
}
