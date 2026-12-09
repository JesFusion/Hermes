#!/usr/bin/env python3

import argparse
import datetime
import json
import sys
import urllib.request

import boto3

SCROLL_TIMEOUT = "1m"
PAGE_SIZE = 500

# Uses the scroll API, not a single _search, because a plain query caps out at whatever
# "size" is and silently misses documents beyond that page; scroll_id carries state
# across requests to page through the full index.
def scroll_index(es_url, index_name):
    search_url = f"{es_url}/{index_name}/_search?scroll={SCROLL_TIMEOUT}"
    body = json.dumps({"size": PAGE_SIZE, "query": {"match_all": {}}}).encode("utf-8")
    request = urllib.request.Request(url=search_url, data=body, method="POST", headers={"Content-Type": "application/json"})

    with urllib.request.urlopen(request, timeout=30) as response:
        payload = json.loads(response.read())

    scroll_id = payload.get("_scroll_id")
    hits = payload.get("hits", {}).get("hits", [])

    while hits:
        for hit in hits:
            yield hit["_source"]

        scroll_url = f"{es_url}/_search/scroll"
        scroll_body = json.dumps({"scroll": SCROLL_TIMEOUT, "scroll_id": scroll_id}).encode("utf-8")
        scroll_request = urllib.request.Request(url=scroll_url, data=scroll_body, method="POST", headers={"Content-Type": "application/json"})
        with urllib.request.urlopen(scroll_request, timeout=30) as response:
            payload = json.loads(response.read())
        scroll_id = payload.get("_scroll_id")
        hits = payload.get("hits", {}).get("hits", [])

def main():
    parser = argparse.ArgumentParser(description="Export today's hermes-logs-* Elasticsearch index to S3.")
    parser.add_argument("--es-url", default="http://localhost:9200", help="Elasticsearch base URL (port-forward this first if running outside the cluster).")
    parser.add_argument("--bucket", required=True, help="S3 bucket to upload the backup into.")
    parser.add_argument("--region", default="us-east-1")
    args = parser.parse_args()

    today = datetime.date.today().strftime("%Y.%m.%d")
    index_name = f"hermes-logs-{today}"
    output_key = f"elk-backups/{index_name}.ndjson"

    print(f"exporting index {index_name} from {args.es_url}...")
    document_count = 0
    lines = []
    for document in scroll_index(es_url=args.es_url, index_name=index_name):
        lines.append(json.dumps(document))
        document_count += 1

    if document_count == 0:
        print(f"no documents found in {index_name}, nothing to upload")
        sys.exit(0)

    body = "\n".join(lines).encode("utf-8")

    s3_client = boto3.client(service_name="s3", region_name=args.region)
    s3_client.put_object(Bucket=args.bucket, Key=output_key, Body=body, ServerSideEncryption="AES256")

    print(f"uploaded {document_count} documents ({len(body)} bytes) to s3://{args.bucket}/{output_key}")

if __name__ == "__main__":
    main()
