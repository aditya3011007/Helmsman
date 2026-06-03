"use client";

import { useRouter, useSearchParams } from "next/navigation";
import * as React from "react";
import { toast } from "sonner";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

type Mode = "login" | "register";

/** Pull a human message out of the gateway's error shapes. */
function errorMessage(data: unknown, fallback: string): string {
  if (data && typeof data === "object") {
    const d = data as Record<string, unknown>;
    if (d.fields && typeof d.fields === "object") {
      const first = Object.values(d.fields as Record<string, string>)[0];
      if (typeof first === "string") return first;
    }
    if (typeof d.message === "string") return d.message;
    if (d.error === "email_taken") return "That email is already registered.";
    if (d.error === "invalid_credentials") return "Invalid email or password.";
  }
  return fallback;
}

export function AuthForm({ mode }: { mode: Mode }) {
  const router = useRouter();
  const params = useSearchParams();
  const [email, setEmail] = React.useState("");
  const [password, setPassword] = React.useState("");
  const [error, setError] = React.useState<string | null>(null);
  const [loading, setLoading] = React.useState(false);

  const isRegister = mode === "register";

  function validate(): string | null {
    if (!/^[^@\s]+@[^@\s]+\.[^@\s]+$/.test(email)) return "Enter a valid email address.";
    if (isRegister && password.length < 10)
      return "Password must be at least 10 characters.";
    if (!password) return "Enter your password.";
    return null;
  }

  async function onSubmit(e: React.FormEvent) {
    e.preventDefault();
    const clientError = validate();
    if (clientError) {
      setError(clientError);
      return;
    }
    setError(null);
    setLoading(true);
    try {
      const res = await fetch(`/api/auth/${mode}`, {
        method: "POST",
        headers: { "content-type": "application/json" },
        body: JSON.stringify({ email, password }),
      });
      if (res.ok) {
        toast.success(isRegister ? "Account created" : "Welcome back");
        const dest = params.get("from") ?? "/workflows";
        router.push(dest);
        router.refresh();
        return;
      }
      const data = await res.json().catch(() => ({}));
      const msg = errorMessage(data, "Something went wrong. Try again.");
      setError(msg);
      toast.error(msg);
    } catch {
      setError("Network error — is the gateway reachable?");
    } finally {
      setLoading(false);
    }
  }

  return (
    <form onSubmit={onSubmit} className="flex flex-col gap-4" noValidate>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="email">Email</Label>
        <Input
          id="email"
          type="email"
          autoComplete="email"
          value={email}
          onChange={(e) => setEmail(e.target.value)}
          placeholder="you@example.com"
          required
        />
      </div>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="password">Password</Label>
        <Input
          id="password"
          type="password"
          autoComplete={isRegister ? "new-password" : "current-password"}
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          placeholder={isRegister ? "At least 10 characters" : "••••••••"}
          required
        />
      </div>
      {error ? (
        <p role="alert" className="text-sm text-destructive">
          {error}
        </p>
      ) : null}
      <Button type="submit" disabled={loading}>
        {loading
          ? isRegister
            ? "Creating account…"
            : "Signing in…"
          : isRegister
            ? "Create account"
            : "Log in"}
      </Button>
    </form>
  );
}
