import { faDatabase } from "@fortawesome/sharp-solid-svg-icons/faDatabase";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";

export function Mark() {
  return <FontAwesomeIcon icon={faDatabase} className="brand-mark" />;
}

export function Wordmark() {
  return (
    <div className="wordmark">
      <Mark />
      <span>
        <span className="wordmark-db">db</span>
        <span className="wordmark-select">Select</span>
      </span>
    </div>
  );
}

export function Copyright() {
  return <p className="copyright">© 2026 Hypoxia, LLC. All rights reserved.</p>;
}
