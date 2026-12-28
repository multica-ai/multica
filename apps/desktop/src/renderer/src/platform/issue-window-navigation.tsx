import { EntityWindowNavigationProvider } from "./entity-window-navigation";

export function IssueWindowNavigationProvider({
  children,
}: {
  children: React.ReactNode;
}) {
  return (
    <EntityWindowNavigationProvider kind="issue">
      {children}
    </EntityWindowNavigationProvider>
  );
}
