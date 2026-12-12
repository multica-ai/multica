"use client";

import { Suspense } from "react";
import { useSearchParams } from "next/navigation";
import { BotChannelBindPage } from "@multica/views/messaging-channels";

function BindPageContent() {
  const token = useSearchParams().get("token");
  return <BotChannelBindPage key={token} provider="express" token={token} />;
}

export default function Page() {
  return (
    <Suspense fallback={null}>
      <BindPageContent />
    </Suspense>
  );
}
