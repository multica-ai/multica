"use client";

import { Suspense } from "react";
import { useSearchParams } from "next/navigation";
import { ChannelBindPage } from "@multica/views/channel-binding";

// /dingtalk/bind?token=<raw> is where the bot's "link your account" message leads.
// Suspense wraps useSearchParams per Next.js's CSR-bailout rule.
function BindPageContent() {
  const token = useSearchParams().get("token");
  return <ChannelBindPage platform="dingtalk" token={token} />;
}

export default function Page() {
  return (
    <Suspense fallback={null}>
      <BindPageContent />
    </Suspense>
  );
}
