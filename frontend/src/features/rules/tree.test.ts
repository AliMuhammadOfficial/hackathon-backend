import { expect, test } from 'vitest'
import type { Comparison, Condition } from '@/api/types'
import { addAt, removeAt, setMode, settingProblems, updateAt } from './tree'

const above = (value: number): Comparison => ({ left: { price: {} }, op: 'gt', right: { value } })
const [a, b, c, d] = [1, 2, 3, 4].map(above)

test('update replaces the node at a path, at the root and nested', () => {
  expect(updateAt(a, [], b)).toBe(b)
  expect(updateAt({ all: [a, b] }, [1], c)).toEqual({ all: [a, c] })
  expect(updateAt({ all: [a, { any: [b, c] }] }, [1, 0], d)).toEqual({ all: [a, { any: [d, c] }] })
})

test('add wraps a single comparison and appends to a group', () => {
  expect(addAt(a, [], b)).toEqual({ all: [a, b] })
  expect(addAt({ any: [a, b] }, [], c)).toEqual({ any: [a, b, c] })
  expect(addAt({ all: [a, { any: [b, c] }] }, [1], d)).toEqual({ all: [a, { any: [b, c, d] }] })
})

test('remove drops a child and collapses a group left with one', () => {
  expect(removeAt({ all: [a, b, c] }, [1])).toEqual({ all: [a, c] })
  expect(removeAt({ any: [a, b] }, [0])).toBe(b)
  // Nested: the inner group is left with one child and gives way to it.
  expect(removeAt({ all: [a, { any: [b, c] }] }, [1, 0])).toEqual({ all: [a, c] })
  // The outer group is left with only the inner group, which becomes the root.
  expect(removeAt({ all: [a, { any: [b, c] }] }, [0])).toEqual({ any: [b, c] })
  expect(removeAt({ all: [a, { any: [b, c] }] }, [1])).toBe(a)
  // A group that arrives with one child is emptied, not collapsed: draftProblems reports it.
  expect(removeAt({ all: [a] }, [0])).toEqual({ all: [] })
  expect(removeAt(a, [])).toBe(a)
})

test('switching between all and any keeps the children', () => {
  expect(setMode({ all: [a, b] }, [], 'any')).toEqual({ any: [a, b] })
  expect(setMode({ all: [a, { any: [b, c] }] }, [1], 'all')).toEqual({ all: [a, { all: [b, c] }] })
  expect(setMode(a, [], 'any')).toBe(a)
})

test('the tree that goes in is never changed', () => {
  const tree: Condition = { all: [a, { any: [b, c] }] }
  const before = structuredClone(tree)
  updateAt(tree, [1, 0], d)
  addAt(tree, [1], d)
  removeAt(tree, [1, 0])
  setMode(tree, [1], 'all')
  expect(tree).toEqual(before)
})

test('a path that leads through a comparison changes nothing', () => {
  expect(updateAt(a, [0], b)).toBe(a)
  expect(removeAt(a, [0])).toBe(a)
})

test('an emptied or zero indicator setting is a problem, an absent one is not', () => {
  const rsi = (time_period?: number): Condition => ({
    left: { indicator: { name: 'rsi', interval: '5min', ...(time_period === undefined ? {} : { time_period }) } },
    op: 'lt',
    right: { value: 30 },
  })
  expect(settingProblems(rsi(14))).toEqual([])
  expect(settingProblems(rsi())).toEqual([])
  expect(settingProblems(rsi(NaN))).toHaveLength(1)
  expect(settingProblems({ all: [a, { any: [b, rsi(0)] }] })).toHaveLength(1)
})
