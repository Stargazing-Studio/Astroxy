'use client'

import { Cell, Pie, PieChart, ResponsiveContainer } from 'recharts'
import { dashboardStats } from '@/lib/mock-data'

const data = [
  { name: 'Healthy', value: dashboardStats.healthyNodes, color: 'oklch(0.7 0.18 145)' },
  { name: 'Pending', value: dashboardStats.pendingNodes, color: 'oklch(0.8 0.15 85)' },
  { name: 'Unavailable', value: dashboardStats.unavailableNodes, color: 'oklch(0.6 0.22 25)' },
  { name: 'Blacklisted', value: dashboardStats.blacklistedNodes, color: 'oklch(0.65 0.2 300)' },
]

export function HealthDonut() {
  const healthyPercentage = Math.round(
    (dashboardStats.healthyNodes / dashboardStats.totalNodes) * 100
  )

  return (
    <div className="flex h-[280px] flex-col rounded-2xl border border-border bg-card p-5">
      <div className="mb-4">
        <h3 className="text-sm font-medium text-foreground">Health Ratio</h3>
        <p className="text-xs text-muted-foreground">Node status distribution</p>
      </div>
      <div className="flex flex-1 items-center justify-center gap-4">
        <div className="relative h-[130px] w-[130px] shrink-0">
          <ResponsiveContainer width="100%" height="100%">
            <PieChart>
              <Pie
                data={data}
                cx="50%"
                cy="50%"
                innerRadius={40}
                outerRadius={58}
                paddingAngle={3}
                dataKey="value"
                strokeWidth={0}
              >
                {data.map((entry, index) => (
                  <Cell key={`cell-${index}`} fill={entry.color} />
                ))}
              </Pie>
            </PieChart>
          </ResponsiveContainer>
          <div className="absolute inset-0 flex flex-col items-center justify-center">
            <span className="text-xl font-bold text-foreground">{healthyPercentage}%</span>
            <span className="text-[10px] text-muted-foreground">Healthy</span>
          </div>
        </div>
        <div className="flex flex-col gap-2">
          {data.map((item) => (
            <div key={item.name} className="flex items-center gap-2">
              <div
                className="h-2 w-2 rounded-full"
                style={{ backgroundColor: item.color }}
              />
              <span className="text-xs text-muted-foreground">{item.name}</span>
              <span className="text-xs font-medium text-foreground">{item.value}</span>
            </div>
          ))}
        </div>
      </div>
    </div>
  )
}
