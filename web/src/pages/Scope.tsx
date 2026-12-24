import { Page, PageHeader } from '../components/layout/PageHeader'
import { ScopeTab } from './Tasks'

export default function Scope() {
  return (
    <Page>
      <PageHeader
        title="Scope"
        description="Approve or decline scope entries that agents propose, and manage the enforced engagement scope. Entries awaiting approval are not enforced until you approve them."
      />
      <ScopeTab />
    </Page>
  )
}
