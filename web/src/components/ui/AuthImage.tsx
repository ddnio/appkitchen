import {
  useEffect,
  useRef,
  useState,
  type ImgHTMLAttributes,
  type ReactNode,
} from "react";
import { getOwnerId, isAbortError, isClientAuthenticated } from "../../api/client";

export interface AuthImageProps
  extends Omit<ImgHTMLAttributes<HTMLImageElement>, "src" | "onError"> {
  src: string;
  alt: string;
  fallback?: ReactNode;
  onError?: () => void;
}

/**
 * Fetches an owner-protected image with the same identity rules as `api/client.ts`: the
 * HttpOnly session cookie always rides along same-origin, and guests add `X-Owner`
 * (never `?owner=` in URLs). Signed-in users omit `X-Owner` so the session cookie wins.
 * Renders it via an ephemeral `blob:` object URL, aborts in-flight fetches on change/unmount,
 * and always revokes created object URLs to avoid memory leaks.
 */
export function AuthImage({
  src,
  alt,
  fallback = null,
  onError,
  onLoad,
  className,
  ...rest
}: AuthImageProps) {
  const [blobUrl, setBlobUrl] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  const onErrorRef = useRef(onError);

  useEffect(() => {
    onErrorRef.current = onError;
  }, [onError]);

  useEffect(() => {
    if (!src) {
      setBlobUrl(null);
      setFailed(true);
      return;
    }

    const controller = new AbortController();
    let createdUrl: string | null = null;
    let active = true;

    setFailed(false);
    setBlobUrl(null);

    void fetch(src, {
      method: "GET",
      headers: isClientAuthenticated() ? {} : { "X-Owner": getOwnerId() },
      credentials: "same-origin",
      signal: controller.signal,
    })
      .then(async (res) => {
        if (!res.ok) {
          throw new Error(`HTTP ${res.status}`);
        }
        return res.blob();
      })
      .then((blob) => {
        if (!active || controller.signal.aborted) {
          return;
        }
        const url = URL.createObjectURL(blob);
        createdUrl = url;
        setBlobUrl(url);
      })
      .catch((err) => {
        if (!active || controller.signal.aborted || isAbortError(err)) {
          return;
        }
        setBlobUrl(null);
        setFailed(true);
        onErrorRef.current?.();
      });

    return () => {
      active = false;
      controller.abort();
      if (createdUrl) {
        URL.revokeObjectURL(createdUrl);
        createdUrl = null;
      }
    };
  }, [src]);

  if (failed) {
    return <>{fallback}</>;
  }

  if (!blobUrl) {
    return null;
  }

  return (
    <img
      src={blobUrl}
      alt={alt}
      className={className}
      onLoad={onLoad}
      onError={() => {
        setFailed(true);
        onErrorRef.current?.();
      }}
      {...rest}
    />
  );
}
