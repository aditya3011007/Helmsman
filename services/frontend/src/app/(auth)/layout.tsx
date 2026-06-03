import { Anchor } from "lucide-react";
import Link from "next/link";

export default function AuthLayout({ children }: { children: React.ReactNode }) {
  return (
    <div className="flex min-h-screen flex-col items-center justify-center gap-6 px-6 py-12">
      <Link href="/" className="flex items-center gap-2">
        <Anchor className="h-7 w-7 text-primary" aria-hidden />
        <span className="text-xl font-bold tracking-tight">Helmsman</span>
      </Link>
      <div className="w-full max-w-sm">{children}</div>
    </div>
  );
}
