import { fetch as expoFetch } from "expo/fetch";

export function requestHTTPS(url: string, options: RequestInit) {
  // The Web Fetch API's redirect policy is required for pairing requests.
  return expoFetch(url, options);
}
