import { RequireAuth } from '@/lib/auth-context'
import { CheckJobProvider } from '@/lib/check-job-context'
import { NavigationGuard } from '@/lib/navigation-guard'

export default function ProtectedLayout({
  children,
}: {
  children: React.ReactNode
}) {
  return <RequireAuth><NavigationGuard><CheckJobProvider>{children}</CheckJobProvider></NavigationGuard></RequireAuth>
}
