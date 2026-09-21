/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { act, render, screen, within } from '@testing-library/react'
import type { Table } from '@tanstack/react-table'
import { describe, expect, it } from 'vitest'

import { useDataTable } from '../../hooks/use-data-table'
import { DataTableToolbar } from '../toolbar'

const ROWS = [
  { id: 1, name: 'draft-listing', status: 'draft' },
  { id: 2, name: 'active-listing', status: 'active' },
  { id: 3, name: 'paused-listing', status: 'paused' },
]

const FILTERS = [
  {
    columnId: 'status',
    title: 'Status',
    options: [
      { value: 'draft', label: 'Draft' },
      { value: 'active', label: 'Active' },
      { value: 'paused', label: 'Paused' },
    ],
    singleSelect: true,
  },
]

/**
 * A table configured with only `toolbarProps.filters`, the way the marketplace
 * tables do it: no `columnFilters` or `onColumnFiltersChange` are supplied.
 */
type Row = (typeof ROWS)[number]

function Fixture(props: { onReady?: (table: Table<Row>) => void }) {
  const columns = [
    { accessorKey: 'name', header: 'Name' },
    { accessorKey: 'status', header: 'Status' },
  ]
  const { table } = useDataTable({ data: ROWS, columns })
  props.onReady?.(table)

  return (
    <>
      <DataTableToolbar table={table} filters={FILTERS} />
      <ul aria-label='rows'>
        {table.getRowModel().rows.map((row) => (
          <li key={row.id}>{String(row.getValue('name'))}</li>
        ))}
      </ul>
    </>
  )
}

describe('DataTableToolbar without caller-provided filter state', () => {
  it('renders without crashing when the table holds no columnFilters yet', () => {
    // Regression: reading `columnFilters.length` on an unwired table threw
    // "Cannot read properties of undefined (reading 'length')" and took down
    // the whole page (seen on My Listings and My Channels).
    expect(() => render(<Fixture />)).not.toThrow()
    expect(screen.getByLabelText('rows')).toBeInTheDocument()
  })

  it('holds working filter state without the caller supplying it', () => {
    // Regression: the toolbar read `columnFilters.length` on state that
    // useDataTable never initialised, throwing
    // "Cannot read properties of undefined (reading 'length')" and blanking the
    // whole page on My Listings and My Channels.
    const tables: Table<Row>[] = []
    render(<Fixture onReady={(instance) => tables.push(instance)} />)

    const list = screen.getByLabelText('rows')
    expect(within(list).getAllByRole('listitem')).toHaveLength(ROWS.length)
    expect(tables).toHaveLength(1)
    const [table] = tables
    expect(table.getState().columnFilters).toEqual([])

    // Applying a filter must actually narrow the rows, not just render chrome.
    act(() => {
      table.getColumn('status')?.setFilterValue(['active'])
    })

    const visible = within(screen.getByLabelText('rows'))
      .getAllByRole('listitem')
      .map((item) => item.textContent)
    expect(visible).toEqual(['active-listing'])
  })
})
