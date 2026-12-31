import { api, request } from "../../api";
import { InstallApp } from "../../components/Pwa";
import { useAsyncAction } from "../../components/ui";
import { useDesk } from "../../frame/DeskProvider";
import { Button } from "../../ui/button";
import { ButtonLink } from "../../ui/button-link";
import { Section } from "../../ui/section";
import { SettingRow } from "../../ui/setting-row";

export function AccountAndDevice() {
  const { state, setMessage, prefSaving } = useDesk();
  const { pending, run } = useAsyncAction();

  const switchTo = (as: string) => run(async () => {
    try {
      await prefSaving.settled();
      await request(`/v1/sample-account?as=${encodeURIComponent(as)}`, { method: "POST" });
      window.location.reload();
    } catch (error) {
      setMessage((error as Error).message);
    }
  });

  const signOut = () => run(async () => {
    try {
      await prefSaving.settled();
      await api.logout();
      window.location.reload();
    } catch (error) {
      console.error(error);
    }
  });

  return <Section title="Account and device">
    <SettingRow label="Schedules" hint="Recurring jobs and source checks." control={<ButtonLink to="/schedules">Schedules</ButtonLink>} />
    {state.demo
      ? <SettingRow label="Sample accounts" hint="Switch sample accounts to test restricted report sharing.">
        <Button onClick={() => switchTo("james")}>Use sample owner</Button>
        <Button onClick={() => switchTo("reviewer")}>Use sample reviewer</Button>
      </SettingRow>
      : <>
        <SettingRow label="Learned proposals" hint="What your hobs would like to keep." control={<ButtonLink to="/learned">Review learned proposals</ButtonLink>} />
        <SettingRow label="This device" hint="Install Hob, or sign out here." control={<Button busy={pending} onClick={signOut}>Sign out</Button>}>
          <InstallApp />
        </SettingRow>
      </>}
  </Section>;
}
