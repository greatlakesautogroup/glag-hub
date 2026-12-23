import { Button } from "antd";

export function Retry({ message, onRetry }: { message: string; onRetry: () => void }) {
  return <div className="empty" role="alert">{message}<Button onClick={onRetry}>Try again</Button></div>;
}

export function MissingUser() {
  return (
    <div className="empty">
      This user is no longer in the directory.
      <a href="#/users">Back to users</a>
    </div>
  );
}
