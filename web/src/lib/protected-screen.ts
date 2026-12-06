import type { DeviceInfo } from './api';

/** What the UI says about a phone whose screen is protected from capture. */
export interface ProtectedScreen {
  /** Short chip text. */
  label: string;
  /** Overlay heading. */
  title: string;
  /** Why the picture is black, and that control still works. */
  body: string;
}

/**
 * The message for a phone showing a protected (FLAG_SECURE) window, or null.
 * Android draws such a window black in any capture, so Batter can't show it;
 * it can say why. Only a running session counts: without one there is no
 * picture to explain.
 */
export function protectedScreen(device: Pick<DeviceInfo, 'has_session' | 'protected_app'> | null | undefined): ProtectedScreen | null {
  const app = device?.protected_app?.trim();
  if (!device?.has_session || !app) return null;
  return {
    label: 'Protected',
    title: 'Protected screen',
    body: `${app} hides this screen from capture, so it shows black here. Touch and keys still reach the phone.`,
  };
}
