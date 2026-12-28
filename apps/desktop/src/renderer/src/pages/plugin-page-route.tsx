import { useParams } from "react-router-dom";
import { PluginPageRoute } from "@multica/views/plugins";

export function DesktopPluginPageRoute() {
  const { pluginKey = "", surfaceKey = "" } = useParams<{
    pluginKey: string;
    surfaceKey: string;
  }>();
  return <PluginPageRoute pluginKey={pluginKey} surfaceKey={surfaceKey} />;
}
