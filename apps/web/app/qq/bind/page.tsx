"use client";

import { Suspense } from "react";
import { useSearchParams } from "next/navigation";
import { QQBindPage } from "@multica/views/qq";

// /qq/bind?token=<raw> is the bot's "link your account" destination.
// Suspense wraps useSearchParams per Next.js 15's CSR-bailout rule.
function QQBindPageContent() {
  const searchParams = useSearchParams();
  const token = searchParams.get("token");
  return <QQBindPage token={token} />;
}

export default function Page() {
  return (
    <Suspense fallback={null}>
      <QQBindPageContent />
    </Suspense>
  );
}
