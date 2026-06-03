"use client";

import { Anchor } from "lucide-react";
import Link from "next/link";
import { usePathname } from "next/navigation";

import { NAV_ITEMS } from "@/components/shell/nav";
import { cn } from "@/lib/utils";

/** Desktop vertical sidebar (hidden on narrow viewports — see MobileNav). */
export function Sidebar() {
  const pathname = usePathname();
  return (
    <aside className="hidden w-60 shrink-0 flex-col gap-1 border-r bg-card px-3 py-4 md:flex">
      <Link
        href="/workflows"
        className="mb-4 flex items-center gap-2 px-2 text-lg font-bold tracking-tight"
      >
        <Anchor className="h-5 w-5 text-primary" aria-hidden />
        Helmsman
      </Link>
      <nav className="flex flex-col gap-1">
        {NAV_ITEMS.map((item) => {
          const active = pathname.startsWith(item.href);
          return (
            <Link
              key={item.href}
              href={item.href}
              className={cn(
                "flex items-center gap-2 rounded-md px-3 py-2 text-sm transition-colors",
                active
                  ? "bg-accent font-medium text-accent-foreground"
                  : "text-muted-foreground hover:bg-accent/50 hover:text-foreground",
              )}
            >
              <item.icon className="h-4 w-4" />
              {item.label}
            </Link>
          );
        })}
      </nav>
    </aside>
  );
}
