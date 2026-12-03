import React, { useEffect, useState } from "react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { BrowserRouter, Link, Navigate, Route, Routes } from "react-router-dom";
import { loginPersona, type Role, type Session } from "./api/client";
import { DisclaimerBanner } from "./components/Common";
import { BusinessPortal } from "./pages/BusinessPortal";
import { OpsPortal } from "./pages/OpsPortal";
import { CustomerServicePortal } from "./pages/CustomerServicePortal";

const queryClient = new QueryClient();

const DEMO_PERSONAS: Array<{ label: string; email: string; role: Role }> = [
  { label: "Finance Operator", email: "finance@demo.invoiceflow.local", role: "FINANCE" },
  { label: "Platform SRE", email: "sre@demo.invoiceflow.local", role: "SRE" },
  { label: "Customer Service", email: "support@demo.invoiceflow.local", role: "SUPPORT" },
  { label: "Compliance Auditor", email: "auditor@demo.invoiceflow.local", role: "AUDITOR" },
  { label: "Platform Admin", email: "admin@demo.invoiceflow.local", role: "ADMIN" }
];

export function AppShell({ initialSession }: { initialSession?: Session }) {
  const [session, setSession] = useState<Session | null>(initialSession || null);
  const [err, setErr] = useState("");

  useEffect(() => {
    if (!session) {
      void loginPersona("finance@demo.invoiceflow.local", "FINANCE")
        .then(setSession)
        .catch(() => setErr("API offline — start backend via make up or run dev server"));
    }
  }, [session]);

  const switchPersona = async (email: string, role: Role) => {
    try {
      const s = await loginPersona(email, role);
      setSession(s);
      setErr("");
    } catch {
      setSession({ accessToken: "offline-demo", email, role, entityIds: ["6f1d2c9e-0000-4000-8000-000000000001"] });
    }
  };

  return (
    <div className="min-h-screen flex flex-col">
      <DisclaimerBanner />
      <header className="border-b border-slate-200 bg-white px-6 py-3 flex flex-wrap items-center justify-between gap-4">
        <div className="flex items-center gap-6">
          <span className="text-lg font-extrabold tracking-tight text-slate-900">
            Invoice<span className="text-indigo-600">Flow</span> + Invoice<span className="text-indigo-600">IQ</span>
          </span>
          <nav className="flex gap-4 text-sm font-medium">
            {session && session.role !== "SRE" && session.role !== "SUPPORT" && (
              <Link to="/business" className="text-slate-700 hover:text-indigo-600">Business Portal</Link>
            )}
            {session && (session.role === "SRE" || session.role === "ADMIN") && (
              <Link to="/ops" className="text-slate-700 hover:text-indigo-600">Operations Portal</Link>
            )}
            {session && (session.role === "SUPPORT" || session.role === "FINANCE" || session.role === "ADMIN") && (
              <Link to="/cs" className="text-slate-700 hover:text-indigo-600">Customer Service</Link>
            )}
          </nav>
        </div>

        <div className="flex items-center gap-3">
          <label className="text-xs text-slate-500">Persona:</label>
          <select
            aria-label="Select Demo Persona"
            className="rounded-md border border-slate-300 bg-white px-2.5 py-1 text-xs font-medium"
            value={session?.role || "FINANCE"}
            onChange={(e) => {
              const p = DEMO_PERSONAS.find((x) => x.role === e.target.value);
              if (p) void switchPersona(p.email, p.role);
            }}
          >
            {DEMO_PERSONAS.map((p) => (
              <option key={p.role} value={p.role}>
                {p.label} ({p.role})
              </option>
            ))}
          </select>
        </div>
      </header>

      <main className="mx-auto w-full max-w-7xl flex-1 p-6">
        {err && <div className="mb-4 rounded-lg bg-amber-100 p-3 text-xs text-amber-900">{err}</div>}
        {session ? (
          <Routes>
            <Route path="/business" element={<BusinessPortal session={session} />} />
            <Route path="/ops" element={session.role === "SRE" || session.role === "ADMIN" ? <OpsPortal session={session} /> : <Navigate to="/business" />} />
            <Route path="/cs" element={<CustomerServicePortal session={session} />} />
            <Route path="*" element={<Navigate to={session.role === "SRE" ? "/ops" : session.role === "SUPPORT" ? "/cs" : "/business"} />} />
          </Routes>
        ) : (
          <p className="text-sm text-slate-500">Connecting...</p>
        )}
      </main>
    </div>
  );
}

export default function App() {
  return (
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <AppShell />
      </BrowserRouter>
    </QueryClientProvider>
  );
}
