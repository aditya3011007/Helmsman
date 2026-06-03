"use client";

import Link from "next/link";
import { usePathname } from "next/navigation";

import { NAV_ITEMS } from "@/components/shell/nav";
import { cn } from "@/lib/utils";

/** Compact horizontal nav shown in the topbar on narrow viewports. */
export function MobileNav() {
  const pathname = usePathname();
  return (
    <nav className="flex items-center gap-1 md:hidden">
      {NAV_ITEMS.map((item) => {
        const active = pathname.startsWith(item.href);
        return (
          <Link
            key={item.href}
            href={item.href}
            aria-label={item.label}
            className={cn(
              "flex items-center gap-1.5 rounded-md px-2 py-1.5 text-xs",
              active
                ? "bg-accent font-medium text-accent-foreground"
                : "text-muted-foreground hover:bg-accent/50",
            )}
          >
            <item.icon className="h-4 w-4" />
            <span>{item.label}</span>
          </Link>
        );
      })}
    </nav>
  );
}
