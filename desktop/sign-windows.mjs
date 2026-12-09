import { execFile } from "node:child_process";
import { promisify } from "node:util";

const run = promisify(execFile);

export async function sign(configuration) {
  const { AZURE_SIGN_ENDPOINT, AZURE_SIGN_ALIAS, AZURE_SIGN_TOKEN } = process.env;
  if (!AZURE_SIGN_ENDPOINT || !AZURE_SIGN_ALIAS || !AZURE_SIGN_TOKEN) {
    throw new Error(
      "AZURE_SIGN_ENDPOINT, AZURE_SIGN_ALIAS, and AZURE_SIGN_TOKEN are required to sign",
    );
  }
  const args = [
    "-jar",
    "/opt/jsign.jar",
    "--storetype",
    "TRUSTEDSIGNING",
    "--keystore",
    AZURE_SIGN_ENDPOINT,
    "--storepass",
    "env:AZURE_SIGN_TOKEN",
    "--alias",
    AZURE_SIGN_ALIAS,
    "--alg",
    "SHA-256",
    "--tsaurl",
    "http://timestamp.acs.microsoft.com",
    "--tsmode",
    "RFC3161",
    "--tsretries",
    "3",
    "--replace",
    "--name",
    configuration.name,
  ];
  if (configuration.site) {
    args.push("--url", configuration.site);
  }
  args.push(configuration.path);
  const { stdout, stderr } = await run("java", args);
  process.stdout.write(stdout);
  process.stderr.write(stderr);
}
