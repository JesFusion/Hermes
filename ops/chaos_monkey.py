#!/usr/bin/env python3

import argparse
import random
import sys

import boto3
from botocore.exceptions import ClientError

PROJECT_TAG_VALUE = "hermes-dispatch"

def find_running_instances(ec2_client):
    response = ec2_client.describe_instances(
        Filters=[
            {"Name": "tag:Project", "Values": [PROJECT_TAG_VALUE]},
            {"Name": "instance-state-name", "Values": ["running"]},
        ]
    )
    instances = []
    for reservation in response["Reservations"]:
        for instance in reservation["Instances"]:
            name_tag = next((t["Value"] for t in instance.get("Tags", []) if t["Key"] == "Name"), instance["InstanceId"])
            instances.append({"id": instance["InstanceId"], "name": name_tag})
    return instances

def terminate_instance(ec2_client, instance_id, dry_run):
    try:
        ec2_client.terminate_instances(InstanceIds=[instance_id], DryRun=dry_run)
    except ClientError as exc:
        # DryRunOperation is AWS's expected error for a successful dry-run call, not a failure.
        if exc.response["Error"]["Code"] == "DryRunOperation":
            print(f"[dry-run] would terminate {instance_id} (IAM permissions confirmed valid)")
            return
        raise
    print(f"terminated {instance_id}")

def main():
    parser = argparse.ArgumentParser(description="Hermes chaos monkey: randomly terminates one project EC2 node.")
    parser.add_argument("--region", default="us-east-1", help="AWS region the cluster runs in.")
    parser.add_argument("--dry-run", action="store_true", help="Validate the call without actually terminating anything.")
    parser.add_argument("--yes", action="store_true", help="Skip the interactive confirmation prompt.")
    args = parser.parse_args()

    ec2_client = boto3.client(service_name="ec2", region_name=args.region)
    instances = find_running_instances(ec2_client=ec2_client)

    if not instances:
        print("no running hermes-dispatch instances found, nothing to do")
        sys.exit(0)

    target = random.choice(instances)
    print(f"chaos target selected: {target['name']} ({target['id']})")

    # This confirmation is load-bearing, not boilerplate: terminate_instances is irreversible
    # and the target is chosen at random, so there is no "undo" if the wrong node gets hit.
    if not args.dry_run and not args.yes:
        confirm = input(f"Really terminate {target['name']}? This cannot be undone. [y/N] ")
        if confirm.strip().lower() != "y":
            print("aborted, nothing terminated")
            sys.exit(0)

    terminate_instance(ec2_client=ec2_client, instance_id=target["id"], dry_run=args.dry_run)

    if not args.dry_run:
        print("watch Grafana's 'Worker Replica Count' and 'Queue Depth' panels now:")
        print("k3s should reschedule pods onto the surviving node within roughly 30-60s.")

if __name__ == "__main__":
    main()
