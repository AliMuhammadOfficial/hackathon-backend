import type { Condition, Operand } from '@/api/types'
import { groupItems, indicatorSpec, isGroup } from './condition'

// Where a node sits in the tree: the child index to follow at each group, from the root. [] is the root.
export type Path = number[]

const withItems = (group: Condition, items: Condition[]): Condition => ('any' in group ? { any: items } : { all: items })

// Every operation returns a new tree and leaves the old one alone: a copied draft shares its nodes with the listed rule.
function mapAt(root: Condition, path: Path, change: (node: Condition) => Condition): Condition {
  if (path.length === 0) return change(root)
  if (!isGroup(root)) return root
  const [index, ...rest] = path
  return withItems(
    root,
    groupItems(root).map((item, i) => (i === index ? mapAt(item, rest, change) : item)),
  )
}

export const updateAt = (root: Condition, path: Path, next: Condition): Condition => mapAt(root, path, () => next)

// Adding to a comparison wraps it, so a single condition grows into "all of these".
export const addAt = (root: Condition, path: Path, child: Condition): Condition =>
  mapAt(root, path, (node) => (isGroup(node) ? withItems(node, [...groupItems(node), child]) : { all: [node, child] }))

// A group left with one child is replaced by that child, so the JSON stays minimal. The root is never removed.
export function removeAt(root: Condition, path: Path): Condition {
  if (path.length === 0) return root
  const index = path[path.length - 1]
  return mapAt(root, path.slice(0, -1), (parent) => {
    if (!isGroup(parent)) return parent
    const items = groupItems(parent).filter((_, i) => i !== index)
    return items.length === 1 ? items[0] : withItems(parent, items)
  })
}

export const setMode = (root: Condition, path: Path, mode: 'all' | 'any'): Condition =>
  mapAt(root, path, (node) => {
    if (!isGroup(node)) return node
    return mode === 'all' ? { all: groupItems(node) } : { any: groupItems(node) }
  })

// draftProblems checks numbers and fields only, and an emptied indicator setting would be sent as null.
// A setting that is absent is fine: the engine uses its default.
export function settingProblems(condition: Condition): string[] {
  const bad = (o: Operand) =>
    'indicator' in o &&
    (indicatorSpec(o.indicator.name)?.params ?? []).some((p) => p.key in o.indicator && !(Number(o.indicator[p.key]) > 0 && Number(o.indicator[p.key]) < Infinity))
  const walk = (c: Condition): boolean => (isGroup(c) ? groupItems(c).some(walk) : bad(c.left) || bad(c.right))
  return walk(condition) ? ['Indicator settings must be numbers above zero.'] : []
}
