import { LogoutButton } from "@/components/auth/logout-button";
import { MobileNav } from "@/components/shell/mobile-nav";
import { ThemeToggle } from "@/components/theme-toggle";

/** Top bar: mobile nav (small screens), the signed-in email, theme toggle, logout. */
export function Topbar({ email }: { email: string }) {
  return (
    <header className="flex h-14 shrink-0 items-center justify-between gap-2 border-b bg-background px-4 md:px-6">
      <MobileNav />
      <div className="ml-auto flex items-center gap-2">
        <span className="hidden text-sm text-muted-foreground sm:inline">
          {email}
        </span>
        <ThemeToggle />
        <LogoutButton />
      </div>
    </header>
  );
}
