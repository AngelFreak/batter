// Both tiers share the same low-latency decoder. Thumbnails omit the FPS
// callback and the session restart hook.
export { DeviceVideoPlayer as DeviceThumbnailPlayer } from './device-video';
